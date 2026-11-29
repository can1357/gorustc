package driver

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"cmd/compile/internal/rust/session"
)

// compileContext is the environment of one gorustc invocation.
type compileContext struct {
	inv    *Invocation
	stderr io.Writer
	stdout io.Writer
	wd     string
	// timings is the -Z gorustc-time-passes recorder (nil when off).
	timings *session.Timings
	env     []string
}

func (cx *compileContext) getenv(k string) (string, bool) {
	for i := len(cx.env) - 1; i >= 0; i-- {
		if v, ok := strings.CutPrefix(cx.env[i], k+"="); ok {
			return v, true
		}
	}
	return "", false
}

// abs makes p absolute against the invocation's working directory.
func (cx *compileContext) abs(p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(cx.wd, p)
}

// artifact emits rustc's JSON artifact notification when cargo asked for
// them (`--json=artifacts`); cargo's pipelining starts dependent compiles
// on the "metadata" notification.
func (cx *compileContext) artifact(path, emit string) {
	if !cx.inv.JSONArtifacts {
		return
	}
	b, _ := json.Marshal(struct {
		Type     string `json:"$message_type"`
		Artifact string `json:"artifact"`
		Emit     string `json:"emit"`
	}{"artifact", path, emit})
	fmt.Fprintf(cx.stderr, "%s\n", b)
}

// stableCrateID ports the inputs of rustc's StableCrateId::new: crate name,
// whether it is an executable, the sorted and deduplicated `-C metadata`
// values and the compiler version. It disambiguates same-named crates in
// symbol names and TypeIds.
func stableCrateID(name string, isExe bool, metadata []string) uint64 {
	md := append([]string(nil), metadata...)
	sort.Strings(md)
	h := sha256.New()
	h.Write([]byte(name))
	h.Write([]byte{0})
	if isExe {
		h.Write([]byte("exe"))
	}
	h.Write([]byte{0})
	prev := "\x00none"
	for _, m := range md {
		if m == prev {
			continue
		}
		prev = m
		h.Write([]byte(m))
		h.Write([]byte{0})
	}
	h.Write([]byte(shortVersion))
	return binary.LittleEndian.Uint64(h.Sum(nil))
}

// manifestFor captures the invocation as a library manifest.
func (cx *compileContext) manifestFor() (*Manifest, error) {
	inv := cx.inv
	opt, _ := inv.optLevel()
	m := &Manifest{
		Name:            inv.crateName(),
		RootFile:        cx.abs(inv.Input),
		RootFileName:    inv.Input,
		TargetCfgStamp:  targetCfgStamp(inv.targetThreadLocal(), inv.stdBacktrace()),
		Edition:         inv.Edition,
		Types:           inv.CrateTypes,
		Cfgs:            inv.Cfgs,
		Env:             append([]string(nil), cx.env...),
		WorkDir:         cx.wd,
		StableID:        stableCrateID(inv.crateName(), false, inv.CG.Metadata),
		OptLevel:        opt,
		OptSize:         inv.optSizeKind(),
		DebugAssertions: inv.debugAssertions(),
		OverflowChecks:  inv.overflowChecks(),
		UBChecks:        inv.ubChecks(),
		ContractChecks:  inv.Z.ContractChecks,
		Panic:           inv.panicStrategy(),
		Remap:           inv.RemapPrefixes,
		RemapScope:      inv.RemapScope,
	}
	sort.Strings(m.Env)
	for _, s := range inv.SearchPaths {
		m.SearchPaths = append(m.SearchPaths, SearchPath{Kind: s.Kind, Dir: cx.abs(s.Dir)})
	}
	externs := append(inv.Externs[:len(inv.Externs):len(inv.Externs)], externCrateFlags(cx.abs(inv.Input), inv.Externs, m.SearchPaths)...)
	for _, e := range externs {
		m.Externs = append(m.Externs, ManifestExtern{Name: e.Name, Path: cx.abs(e.Path), NoPrelude: e.NoPrelude, Private: e.Private})
	}
	libs, err := resolveNativeLibs(inv.NativeLibs, m.SearchPaths)
	if err != nil {
		return nil, err
	}
	m.NativeLibs = libs
	return m, nil
}

// resolveNativeLibs finds the archive of every bundled static library, as
// rustc does when it bundles `-l static=NAME` into the rlib: at that point
// the archive must be found in the `-L native=`/`-L all=` directories.
func resolveNativeLibs(libs []session.NativeLib, paths []SearchPath) ([]session.NativeLib, error) {
	out := make([]session.NativeLib, len(libs))
	for i, l := range libs {
		out[i] = l
		if l.Kind != "static" || l.NoBundle {
			continue
		}
		file := "lib" + l.Name + ".a"
		if l.Verbatim {
			file = l.Name
		}
		for _, sp := range paths {
			if sp.Kind != PathNative && sp.Kind != PathAll {
				continue
			}
			p := filepath.Join(sp.Dir, file)
			if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
				out[i].Path = p
				break
			}
		}
		if out[i].Path == "" {
			return nil, fmt.Errorf("could not find native static library `%s`, perhaps an -L flag is missing?", l.Name)
		}
	}
	return out, nil
}

// compileLibrary handles the library crate types (rlib; dylib is treated as
// an rlib): no semantic work, only the manifest as .rlib/.rmeta/.so, the
// dep-info file and cargo's artifact notifications, in rustc's order
// (dep-info, metadata, link).
func (cx *compileContext) compileLibrary(outs *outputFilenames, libTypes []session.CrateType) error {
	inv := cx.inv
	if inv.Input == "" {
		return fmt.Errorf("no input filename given")
	}
	if inv.Input == "-" {
		return fmt.Errorf("compiling a library crate read from stdin is not supported by gorustc (its manifest must name a root file)")
	}
	m, err := cx.manifestFor()
	if err != nil {
		return err
	}
	data := m.Encode()
	var src *CrateSources
	if inv.hasEmit("dep-info") {
		if src, err = scanCrateSources(inv.Input, cx.wd, cx.getenv); err != nil {
			return fmt.Errorf("couldn't read %s: %v", inv.Input, err)
		}
	}
	return cx.writeLibraryOutputs(outs, libTypes, src, cx.getenv, data, data)
}

// writeLibraryOutputs writes a library crate's outputs in rustc's order,
// each followed by its cargo artifact notification: the dep-info file
// (from src, with env-dep values from getenv), the metadata (.rmeta, when
// --emit=metadata), then the link outputs (.rlib, or the .so of a dylib)
// holding rlib. Cargo's pipelining starts dependent compiles on the
// "metadata" notification, so it precedes the link outputs.
func (cx *compileContext) writeLibraryOutputs(outs *outputFilenames, libTypes []session.CrateType, src *CrateSources, getenv func(string) (string, bool), rmeta, rlib []byte) error {
	inv := cx.inv
	var linkOuts []string
	if inv.hasEmit("link") {
		for _, t := range libTypes {
			linkOuts = append(linkOuts, outs.linkPath(t))
		}
	}
	metaOut := ""
	if inv.hasEmit("metadata") {
		metaOut = outs.path("metadata")
	}
	if inv.hasEmit("dep-info") {
		depOut := outs.path("dep-info")
		targets := []string{depOut}
		targets = append(targets, linkOuts...)
		if metaOut != "" {
			targets = append(targets, metaOut)
		}
		if err := writeDepInfo(depOut, cx.wd, targets, src, getenv, inv.Z.ChecksumHashAlgorithm); err != nil {
			return fmt.Errorf("error writing dependencies to `%s`: %v", depOut, err)
		}
		cx.artifact(depOut, "dep-info")
	}
	if metaOut != "" {
		if err := writeFileAtomic(cx.abs(metaOut), rmeta); err != nil {
			return fmt.Errorf("failed to write %s: %v", metaOut, err)
		}
		cx.artifact(metaOut, "metadata")
	}
	for _, p := range linkOuts {
		if err := writeFileAtomic(cx.abs(p), rlib); err != nil {
			return fmt.Errorf("failed to write %s: %v", p, err)
		}
		cx.artifact(p, "link")
	}
	return nil
}

// procMacroSidecarPath is where the manifest describing a delegated
// proc-macro crate is written: next to its .so with extension
// `.gorustc`.
func procMacroSidecarPath(so string) string {
	return strings.TrimSuffix(so, ".so") + ".gorustc"
}

// writeProcMacroSidecar records a proc-macro crate compiled by the real
// rustc (hybrid mode) so final compiles can describe it: root file,
// edition, cfgs.
func writeProcMacroSidecar(inv *Invocation) error {
	if inv.Input == "" || inv.Input == "-" || !inv.hasEmit("link") {
		return nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	cx := &compileContext{inv: inv, wd: wd, env: os.Environ()}
	m, err := cx.manifestFor()
	if err != nil {
		return err
	}
	so := inv.outputFilenames().linkPath(session.CrateProcMacro)
	return writeFileAtomic(cx.abs(procMacroSidecarPath(so)), m.Encode())
}
