package driver

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"cmd/compile/internal/rust/metadata"
	"cmd/compile/internal/rust/session"
)

// isMetadata reports whether data is gorustc metadata or an rlib (which
// can only hold metadata: gorustc never links rlibs).
func isMetadata(data []byte) bool {
	return bytes.HasPrefix(data, []byte(metadata.Magic)) || bytes.HasPrefix(data, []byte("!<arch>\n"))
}

func identityKey(name string, stableID uint64) string {
	return name + "#" + strconv.FormatUint(stableID, 16)
}

// fromMetadata places the crate whose metadata is at path in the graph
// from its header alone; no table is read. Its dependencies are resolved
// later by finishMetadata.
func (g *graphLoader) fromMetadata(path string, data []byte) (*loadedCrate, error) {
	h, err := metadata.ReadHeader(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %v (rebuild it: cargo clean)", path, err)
	}
	if h.BuildID != BuildID() || h.CfgStamp != g.cfgStamp {
		return nil, fmt.Errorf("crate `%s` (%s) was compiled by a different gorustc or configuration (rebuild it: cargo clean -p %s)", h.Name, path, h.Name)
	}
	key := identityKey(h.Name, h.StableCrateID)
	if lc := g.byIdentity[key]; lc != nil {
		if lc.header == nil || lc.header.ContentHash != h.ContentHash {
			return nil, fmt.Errorf("two different builds of crate `%s` (stable id %x): %s and %s (rebuild: cargo clean -p %s)", h.Name, h.StableCrateID, lc.crate.Artifact, path, h.Name)
		}
		return lc, nil
	}
	if h.IsSysroot {
		return nil, fmt.Errorf("%s: crate `%s` is a standard library crate built through cargo (-Zbuild-std); gorustc injects the sysroot crates itself and does not support -Zbuild-std", path, h.Name)
	}
	isProcMacro := false
	for _, t := range h.Types {
		isProcMacro = isProcMacro || t == session.CrateProcMacro
	}
	c := &session.Crate{
		Name:             h.Name,
		RootFileName:     h.RootFileName,
		Edition:          h.Edition,
		Types:            h.Types,
		StableID:         h.StableCrateID,
		OptLevel:         h.OptLevel,
		OptSize:          h.OptSize,
		DebugAssertions:  h.DebugAssertions,
		OverflowChecks:   h.OverflowChecks,
		UbChecks:         h.UbChecks,
		ContractChecks:   h.ContractChecks,
		ProcMacroDylib:   h.ProcMacroDylib,
		NativeLibs:       h.NativeLibs,
		LinkSearch:       h.LinkSearch,
		RemapPathPrefix:  h.Remap,
		RemapPathScope:   h.RemapScope,
		VirtualSourceDir: h.VirtualSourceDir,
		Metadata:         path,
		Artifact:         path,
		Env:              map[string]string{},
		// The crate is never expanded again: its own --cfg flags do not
		// matter downstream, only the options that shape its cfg set.
		Cfg: session.NewCfgSet(targetCfg(cfgOptions{
			debugAssertions: h.DebugAssertions,
			overflowChecks:  h.OverflowChecks,
			ubChecks:        h.UbChecks,
			contractChecks:  h.ContractChecks,
			panic:           session.PanicUnwind,
			procMacro:       isProcMacro,
			threadLocal:     g.threadLocal,
		})...),
	}
	if filepath.IsAbs(h.RootFileName) {
		c.RootFile = h.RootFileName
	}
	c.InterfaceHash = h.InterfaceHash
	lc := &loadedCrate{crate: c, header: h}
	g.byIdentity[key] = lc
	return lc, nil
}

// finishMetadata resolves the dependencies of a crate loaded from metadata
// (recursively, depth first) and appends it to the post-order once they
// are placed. Dependencies are named by (name, stable crate id): loaded
// crates first, then the dependency search paths of the root invocation,
// then the sysroot.
func (g *graphLoader) finishMetadata(lc *loadedCrate) error {
	if lc.header == nil || lc.state == 2 {
		return nil
	}
	if lc.state == 1 {
		return fmt.Errorf("cycle in the crate graph through `%s`", lc.crate.Name)
	}
	lc.state = 1
	for _, d := range lc.header.Deps {
		t, err := g.lookupDep(lc.crate.Name, d)
		if err != nil {
			return err
		}
		if err := g.finishMetadata(t); err != nil {
			return err
		}
		lc.deps = append(lc.deps, loadedDep{name: d.Name, target: t, noPrelude: !d.Direct})
	}
	lc.state = 2
	g.order = append(g.order, lc)
	return nil
}

// lookupDep finds dependency d of crate `of`.
func (g *graphLoader) lookupDep(of string, d metadata.Dep) (*loadedCrate, error) {
	if lc := g.byIdentity[identityKey(d.Name, d.StableCrateID)]; lc != nil {
		return lc, nil
	}
	if sc := g.sysrootByName[d.Name]; sc != nil && sc.StableID == d.StableCrateID {
		return &loadedCrate{crate: sc, state: 2}, nil
	}
	cands, err := g.indexName(d.Name)
	if err != nil {
		return nil, err
	}
	for _, c := range cands {
		if c.crate.StableID == d.StableCrateID {
			return c, nil
		}
	}
	return nil, fmt.Errorf("crate `%s` depends on `%s` (stable id %x), which was not found in the -L dependency paths", of, d.Name, d.StableCrateID)
}

// indexName loads the headers of every lib<name>-*.{rmeta,rlib} in the
// root invocation's dependency search paths, once per name. Copies of one
// crate (its .rlib and .rmeta) unify; two different builds with the same
// identity are an error (fromMetadata).
func (g *graphLoader) indexName(name string) ([]*loadedCrate, error) {
	if cands, ok := g.indexed[name]; ok {
		return cands, nil
	}
	var cands []*loadedCrate
	for _, sp := range g.rootSearch {
		if sp.Kind != PathDependency && sp.Kind != PathCrate && sp.Kind != PathAll {
			continue
		}
		ents, err := os.ReadDir(sp.Dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			n := e.Name()
			stem, ok := strings.CutPrefix(n, "lib"+name)
			if !ok || !(strings.HasSuffix(stem, ".rmeta") || strings.HasSuffix(stem, ".rlib")) {
				continue
			}
			stem = strings.TrimSuffix(strings.TrimSuffix(stem, ".rmeta"), ".rlib")
			if stem != "" && stem[0] != '-' {
				continue
			}
			path := filepath.Join(sp.Dir, n)
			data, err := metadata.Map(path)
			if err != nil || !isMetadata(data) {
				continue
			}
			lc := g.byPath[path]
			if lc == nil {
				if lc, err = g.fromMetadata(path, data); err != nil {
					return nil, err
				}
				g.byPath[path] = lc
			}
			if lc.crate.Name == name {
				cands = append(cands, lc)
			}
		}
	}
	g.indexed[name] = cands
	return cands, nil
}
