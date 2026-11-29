// Package driver is gorustc's rustc command-line emulation: it parses the
// rustc options cargo and humans use, answers version and `--print` probes,
// delegates host compiles to the real rustc in hybrid mode, writes library
// crates as manifests (design §4), loads the whole-program crate graph with
// the sysroot crates for final artifacts, hands the session to the
// registered [Pipeline] and links its objects.
package driver

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/session"
)

// Pipeline compiles a fully loaded whole-program session to
// sess.Opts.Output (typically: parse, expand, resolve, lower, generate code
// into objects under sess.Opts.TempDir, then call [Link]). Errors it
// returns are reported as one line; base.Unsupportedf/base.Bugf panics are
// turned into located errors.
type Pipeline func(sess *session.Session) error

var pipeline Pipeline

// RegisterPipeline installs the compilation pipeline. It must be called
// once, at startup, before [Main].
func RegisterPipeline(p Pipeline) {
	if pipeline != nil {
		base.Bugf("driver: pipeline registered twice")
	}
	pipeline = p
}

// Unpretty renders a debug view of the loaded program for `-Z unpretty`.
type Unpretty func(sess *session.Session) (string, error)

var unprettyModes map[string]Unpretty

// RegisterUnpretty installs the renderer for `-Z unpretty=mode` (normal,
// expanded, hir, hir-tree, thir-tree, mir, ...). Stages call it once per
// mode at startup, before [Main].
func RegisterUnpretty(mode string, fn func(sess *session.Session) (string, error)) {
	if unprettyModes == nil {
		unprettyModes = map[string]Unpretty{}
	}
	if _, dup := unprettyModes[mode]; dup {
		base.Bugf("driver: -Zunpretty=%s registered twice", mode)
	}
	unprettyModes[mode] = fn
}

// errNoPipeline is reported for final artifacts while no pipeline exists.
const errNoPipeline = "gorustc: semantic compilation is not available yet"

// Main runs gorustc with the given arguments (without the program name)
// and returns the process exit code.
func Main(args []string) int {
	inv, err := ParseArgs(args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	if runsOnRealRustc(inv, os.Getenv) {
		return delegate(inv)
	}
	var wd string
	if !inv.Version && !inv.Help {
		// Version and help probes (cargo runs `-vV` for every build) need
		// no working directory; skip the stat calls Getwd makes.
		if wd, err = os.Getwd(); err != nil {
			fmt.Fprintf(os.Stderr, "error: gorustc: %v\n", err)
			return 1
		}
	}
	cx := &compileContext{inv: inv, stdout: os.Stdout, stderr: os.Stderr, wd: wd, env: os.Environ()}
	return cx.run()
}

// run executes a non-delegated invocation.
func (cx *compileContext) run() int {
	inv := cx.inv
	if err := inv.applyEnvOptions(cx.getenv); err != nil {
		cx.reportError(err)
		return 1
	}
	if inv.Z.TimePasses {
		cx.timings = session.NewTimings()
		defer cx.timings.Report(cx.stderr)
	}
	if inv.Version {
		writeVersion(cx.stdout, inv.Verbose, cx.getenv)
		return 0
	}
	if inv.Help {
		fmt.Fprint(cx.stdout, usage)
		return 0
	}
	if inv.Target == "" {
		inv.Target = TargetTuple
	}
	if err := inv.applyCrateAttrs(cx.wd); err != nil {
		cx.reportError(err)
		return 1
	}
	if len(inv.Prints) > 0 {
		stop, code := cx.printInfo()
		if stop {
			return code
		}
	}
	compile := cx.compile
	if inv.Z.Unpretty != "" {
		compile = cx.unpretty
	}
	if err := compile(); err != nil {
		cx.reportError(err)
		if ice, ok := err.(*iceError); ok && !ice.Unsupported {
			return 101
		}
		return 1
	}
	return 0
}

// rawError is an error printed verbatim, without rustc's "error: " prefix.
type rawError struct{ msg string }

func (e *rawError) Error() string { return e.msg }

// iceError wraps a base.ICE raised by the pipeline.
type iceError struct {
	*base.ICE
	loc string
}

func (e *iceError) Error() string {
	if e.loc != "" {
		return e.ICE.Error() + "\n  --> " + e.loc
	}
	return e.ICE.Error()
}

// reportError prints err as one diagnostic: rustc-style text, or a JSON
// diagnostic under `--error-format=json` so that cargo renders and counts
// it.
func (cx *compileContext) reportError(err error) {
	rendered := "error: " + err.Error()
	if r, ok := err.(*rawError); ok {
		rendered = r.msg
	}
	if cx.inv.ErrorFormat == "json" {
		b, _ := json.Marshal(struct {
			Type     string   `json:"$message_type"`
			Message  string   `json:"message"`
			Code     any      `json:"code"`
			Level    string   `json:"level"`
			Spans    []string `json:"spans"`
			Children []string `json:"children"`
			Rendered string   `json:"rendered"`
		}{"diagnostic", err.Error(), nil, "error", []string{}, []string{}, rendered + "\n"})
		fmt.Fprintf(cx.stderr, "%s\n", b)
		return
	}
	fmt.Fprintln(cx.stderr, rendered)
}

// unpretty handles `-Z unpretty`: it builds the session as a final compile
// would, whatever the crate type (a library is then itself the root), and
// prints the registered rendering instead of producing artifacts.
func (cx *compileContext) unpretty() error {
	mode := cx.inv.Z.Unpretty
	fn := unprettyModes[mode]
	if fn == nil {
		return &rawError{"gorustc: -Zunpretty=" + mode + " is not available"}
	}
	sess, err := cx.newSession()
	if err != nil {
		return err
	}
	var out string
	err = runGuarded(sess, func() error {
		var err error
		out, err = fn(sess)
		return err
	})
	if err != nil {
		return err
	}
	io.WriteString(cx.stdout, out)
	return nil
}

// NewSession builds the whole-program session a final-artifact compile of
// the rustc command line args would hand to the pipeline: arguments are
// parsed, the graph is loaded from the manifests the externs name plus the
// sysroot crates, and the options are filled. env (KEY=VALUE) and wd stand
// in for the process environment and working directory. Nothing is
// written and no pipeline runs. The root's artifact kind is its first
// final crate type, or its first crate type for a library (which is then
// the root of the graph).
func NewSession(args []string, env []string, wd string) (*session.Session, error) {
	inv, err := ParseArgs(args)
	if err != nil {
		return nil, err
	}
	if inv.Target == "" {
		inv.Target = TargetTuple
	}
	if inv.Target != TargetTuple {
		return nil, fmt.Errorf("gorustc only compiles for %s, not %s", TargetTuple, inv.Target)
	}
	cx := &compileContext{inv: inv, stdout: io.Discard, stderr: io.Discard, wd: wd, env: env}
	if err := inv.applyEnvOptions(cx.getenv); err != nil {
		return nil, err
	}
	if err := inv.applyCrateAttrs(wd); err != nil {
		return nil, err
	}
	if inv.Z.TimePasses {
		cx.timings = session.NewTimings()
	}
	return cx.newSession()
}

// newSession builds the session for the invocation's root artifact.
func (cx *compileContext) newSession() (*session.Session, error) {
	inv := cx.inv
	if inv.Input == "" {
		return nil, fmt.Errorf("no input filename given")
	}
	types := inv.outputCrateTypes()
	kind := types[0]
	for _, t := range types {
		if t == session.CrateBin || t == session.CrateCdylib || t == session.CrateStaticlib {
			kind = t
			break
		}
	}
	return cx.buildSession(inv.outputFilenames(), kind)
}

// compile performs the compilation proper.
func (cx *compileContext) compile() error {
	inv := cx.inv
	if inv.Input == "" {
		return fmt.Errorf("no input filename given")
	}
	for _, e := range inv.Emit {
		switch e.Kind {
		case "dep-info", "metadata", "link":
		default:
			return fmt.Errorf("--emit=%s is not supported by gorustc", e.Kind)
		}
	}
	for _, f := range inv.CG.TargetFeatures {
		if f == "+crt-static" {
			return fmt.Errorf("-C target-feature=+crt-static (static linking of the C runtime) is not supported by gorustc")
		}
	}
	var libTypes, finalTypes []session.CrateType
	for _, t := range inv.outputCrateTypes() {
		switch t {
		case session.CrateRlib, session.CrateDylib:
			libTypes = append(libTypes, t)
		case session.CrateProcMacro:
			return fmt.Errorf("compiling a proc-macro crate for the target is not supported by gorustc (hybrid mode compiles proc macros with the real rustc for the host)")
		default:
			finalTypes = append(finalTypes, t)
		}
	}
	outs := inv.outputFilenames()
	if inv.OutDir != "" {
		// rustc_interface::passes creates it (errors::OutDirError).
		if err := os.MkdirAll(cx.abs(inv.OutDir), 0o777); err != nil {
			return fmt.Errorf("failed to find or create the directory specified by `--out-dir`")
		}
	}
	if len(finalTypes) == 0 || !inv.hasEmit("link") {
		// Library crates, and `cargo check`-style metadata-only compiles of
		// any crate type, do no semantic work: the manifest is the output.
		types := libTypes
		if len(types) == 0 || !inv.hasEmit("link") {
			types = inv.CrateTypes
		}
		return cx.compileLibrary(outs, types)
	}
	if len(libTypes) > 0 {
		if err := cx.compileLibrary(outs, libTypes); err != nil {
			return err
		}
		if cx.isCargoDependency() {
			// A dependency with crate-type = ["lib", "cdylib", ...]: cargo
			// builds every listed type, but dependents only consume the
			// library, and nothing in the build reads the extra artifacts.
			// gorustc skips these whole-program compiles (rustc would
			// produce the files); the primary package's own final
			// artifacts are always built.
			return nil
		}
	}
	// A crate may ask for several final artifacts (a dependency with
	// crate-type = ["lib", "cdylib", "staticlib"]); each is a whole-program
	// compile of its own. The dep-info file is written once: by the library
	// part if there is one, else with the last artifact.
	for i, t := range finalTypes {
		if err := cx.compileFinal(outs, t, len(libTypes) == 0 && i == len(finalTypes)-1); err != nil {
			return err
		}
	}
	return nil
}

// compileFinal builds the session for a bin/cdylib/staticlib and runs the
// pipeline.
func (cx *compileContext) compileFinal(outs *outputFilenames, kind session.CrateType, depInfo bool) error {
	sess, err := cx.buildSession(outs, kind)
	if err != nil {
		return err
	}
	if cx.inv.Z.DumpGraph {
		return dumpGraph(cx.stdout, sess)
	}
	if dir := os.Getenv("GORUSTC_DUMP_GRAPH"); dir != "" {
		f, err := os.Create(filepath.Join(dir, cx.inv.crateName()+cx.inv.CG.ExtraFilename+"."+crateTypeNames[kind]+".json"))
		if err != nil {
			return err
		}
		defer f.Close()
		return dumpGraph(f, sess)
	}
	if pipeline == nil {
		return &rawError{errNoPipeline}
	}
	tmp, err := os.MkdirTemp(cx.abs(outs.outDirOrDot()), "gorustc")
	if err != nil {
		return fmt.Errorf("couldn't create a temp dir: %v", err)
	}
	defer os.RemoveAll(tmp)
	sess.Opts.TempDir = tmp
	if err := openStore(sess); err != nil {
		return err
	}
	err = runPipeline(sess)
	if err2 := closeStore(sess, cx.stderr); err == nil {
		err = err2
	}
	if err != nil {
		return err
	}
	if depInfo && cx.inv.hasEmit("dep-info") {
		src, getenv := depInfoSources(sess.DepInfo)
		if src == nil {
			var err error
			if src, err = scanCrateSources(cx.inv.Input, cx.wd, cx.getenv); err != nil {
				return err
			}
			getenv = cx.getenv
		}
		depOut := outs.path("dep-info")
		if err := writeDepInfo(depOut, cx.wd, []string{depOut, sess.Opts.Output}, src, getenv, cx.inv.Z.ChecksumHashAlgorithm); err != nil {
			return fmt.Errorf("error writing dependencies to `%s`: %v", depOut, err)
		}
		cx.artifact(depOut, "dep-info")
	}
	cx.artifact(sess.Opts.Output, "link")
	return nil
}

// isCargoDependency reports whether cargo is compiling the crate as a
// dependency rather than as a package the user asked for (cargo sets
// CARGO_PRIMARY_PACKAGE for the latter).
func (cx *compileContext) isCargoDependency() bool {
	_, crate := cx.getenv("CARGO_CRATE_NAME")
	_, primary := cx.getenv("CARGO_PRIMARY_PACKAGE")
	return crate && !primary
}

func (o *outputFilenames) outDirOrDot() string {
	if o.outDir == "" {
		return "."
	}
	return o.outDir
}

// runPipeline calls the pipeline, converting base.ICE panics to errors.
func runPipeline(sess *session.Session) error {
	return runGuarded(sess, func() error { return pipeline(sess) })
}

// runGuarded calls fn, converting base.ICE panics to located errors.
func runGuarded(sess *session.Session, fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			ice, ok := r.(*base.ICE)
			if !ok {
				panic(r)
			}
			e := &iceError{ICE: ice}
			if sess.Sources != nil && !ice.Span.IsDummy() {
				e.loc = sess.Sources.Loc(ice.Span)
			}
			err = e
		}
	}()
	return fn()
}

// buildSession loads the graph and fills the options of a final compile.
func (cx *compileContext) buildSession(outs *outputFilenames, kind session.CrateType) (*session.Session, error) {
	defer cx.timings.Start("load crate graph")()
	if inv := cx.inv; inv.Test && inv.panicStrategy() == session.PanicAbort && !inv.Z.PanicAbortTests {
		// rustc_builtin_macros::test_harness: the target's default
		// strategy is unwind, so abort needs the subprocess runner.
		return nil, fmt.Errorf("building tests with panic=abort is not supported without `-Zpanic_abort_tests`")
	}
	inv := cx.inv
	if inv.Input == "-" {
		return nil, fmt.Errorf("compiling a crate read from stdin is not supported by gorustc")
	}
	switch inv.CG.RelocationModel {
	case "", "pic", "pie", "default":
	default:
		return nil, fmt.Errorf("-C relocation-model=%s is not supported by gorustc (only pic)", inv.CG.RelocationModel)
	}
	sysroot := inv.Sysroot
	if sysroot == "" {
		sysroot = toolchainDir()
	}
	libDir := libraryDir(cx.abs(sysroot))
	if _, err := os.Stat(filepath.Join(libDir, "std", "src", "lib.rs")); err != nil {
		return nil, fmt.Errorf("the standard library sources are missing under %s (install the rust-src component of %s)", libDir, toolchainName)
	}
	opt, size := inv.optLevel()
	atoms := append(targetCfg(inv.cfgOptions()), inv.Cfgs...)
	env := make(map[string]string, len(cx.env))
	for _, kv := range cx.env {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	root := &session.Crate{
		Name:            inv.crateName(),
		RootFile:        cx.abs(inv.Input),
		RootFileName:    inv.Input,
		Edition:         inv.Edition,
		Cfg:             session.NewCfgSet(atoms...),
		Env:             env,
		WorkDir:         cx.wd,
		Types:           inv.outputCrateTypes(),
		Test:            inv.Test,
		StableID:        stableCrateID(inv.crateName(), kind == session.CrateBin, inv.CG.Metadata),
		OptLevel:        opt,
		OptSize:         inv.optSizeKind(),
		DebugAssertions: inv.debugAssertions(),
		OverflowChecks:  inv.overflowChecks(),
		UbChecks:        inv.ubChecks(),
		ContractChecks:  inv.Z.ContractChecks,
		NativeLibs:      inv.NativeLibs,
		RemapPathPrefix: inv.RemapPrefixes,
		RemapPathScope:  inv.RemapScope,
	}
	var searchPaths []SearchPath
	for _, sp := range inv.SearchPaths {
		sp.Dir = cx.abs(sp.Dir)
		searchPaths = append(searchPaths, sp)
		if sp.Kind == PathNative || sp.Kind == PathAll || sp.Kind == PathFramework {
			root.LinkSearch = append(root.LinkSearch, sp.Dir)
		}
	}
	externs := make([]ExternFlag, len(inv.Externs))
	for i, e := range inv.Externs {
		e.Path = cx.abs(e.Path)
		externs[i] = e
	}
	externs = append(externs, externCrateFlags(root.RootFile, externs, searchPaths)...)
	so := sysrootOptions{
		libDir:      libDir,
		optLevel:    opt,
		optSize:     inv.optSizeKind(),
		panic:       inv.panicStrategy(),
		backtrace:   inv.stdBacktrace(),
		threadLocal: inv.targetThreadLocal(),
	}
	g, err := LoadGraph(root, externs, searchPaths, so)
	if err != nil {
		return nil, err
	}
	var image *sysrootImage
	if sysrootCacheEnabled(cx.getenv) {
		if image, err = cx.useSysrootCache(g, so); err != nil {
			return nil, err
		}
	}
	libs, err := graphNativeLibs(g)
	if err != nil {
		return nil, err
	}
	strip := inv.CG.Strip
	if strip == "" {
		strip = "none"
	}
	sources := base.NewSourceMap()
	sess := &session.Session{
		Opts: session.Options{
			Output:                 outs.linkPath(kind),
			Kind:                   kind,
			Panic:                  inv.panicStrategy(),
			LinkSearch:             graphLinkSearch(g),
			LinkArgs:               inv.CG.LinkArgs,
			NativeLibs:             libs,
			Jobs:                   inv.Z.Threads,
			OptLevel:               opt,
			OptSize:                size,
			MirOptions:             inv.Z.Mir,
			OptimizeSSA:            inv.Z.SSAOpt != nil && *inv.Z.SSAOpt,
			DebugInfo:              inv.CG.DebugInfo,
			Strip:                  strip,
			Linker:                 inv.CG.Linker,
			DefaultLinkerLibraries: inv.CG.DefaultLinkerLibraries,
			ProcMacroServer:        procMacroServer(cx.abs(sysroot)),
			Test:                   inv.Test,
			PanicAbortTests:        inv.Test && inv.panicStrategy() == session.PanicAbort && inv.Z.PanicAbortTests,
			Unpretty:               inv.Z.Unpretty,
			ZFlags:                 inv.Z.Flags,
		},
		Graph:   g,
		Sources: sources,
		Diag:    &base.Handler{Sources: sources},
		Timings: cx.timings,
		BuildID: BuildID(),
	}
	sess.Opts.LinkStd = inv.linkStd(kind, opt)
	if sess.Opts.LinkStd == session.LinkStdDynamic {
		if image == nil {
			// No image (sysroot cache off or no builder): std's code is
			// compiled into the artifact.
			sess.Opts.LinkStd = session.LinkStdStatic
		} else {
			sess.Opts.StdImage, sess.Opts.StdImageExports = image.image, image.exports
			if v, _ := cx.getenv(imageSmokeEnv); v == "" {
				touchLastUsed(image.dir)
			}
		}
	}
	sess.Opts.ExternalLinker = inv.externalLinkerReason()
	if v, _ := cx.getenv("GORUSTC_LINK_INCREMENTAL"); opt == 0 && v != "0" && (kind == session.CrateBin || kind == session.CrateCdylib) {
		sess.Opts.IncrementalLink = true
	}
	cache, err := cacheOptions(cx.getenv, cx.abs(outs.outDirOrDot()), inv.Z.TimePasses)
	if err != nil {
		return nil, err
	}
	sess.Opts.Cache = cache
	if sess.Opts.Incr, err = incrMode(cx.getenv); err != nil {
		return nil, err
	}
	sess.Opts.FrontEndState = inv.Z.FEState
	if p, _ := cx.getenv("GORUSTC_DUMP_HIR_HASHES"); p != "" {
		sess.Opts.DumpHirHashes = cx.abs(p)
	}
	if p, _ := cx.getenv("GORUSTC_DUMP_CRATE_TABLES"); p != "" {
		sess.Opts.DumpCrateTables = cx.abs(p)
	}
	if v, _ := cx.getenv("GORUSTC_FE_VERIFY"); v != "" && v != "0" {
		sess.Opts.FrontEndVerify = true
	}
	sess.Opts.CacheKey = cacheKey(sess, targetCfgStamp(so.threadLocal, so.backtrace))
	if cache.Mode == session.CacheVerify {
		sess.CacheVerified = &session.CacheVerified{}
	}
	for _, p := range inv.Prints {
		switch p.Kind {
		case "link-args":
			sess.Opts.PrintLinkArgs = true
		case "native-static-libs":
			sess.Opts.PrintNativeStaticLibs = true
		}
	}
	return sess, nil
}

// procMacroServer returns the toolchain's proc-macro server, or "" if it
// is not installed.
func procMacroServer(toolchain string) string {
	p := filepath.Join(toolchain, "libexec", "rust-analyzer-proc-macro-srv")
	if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
		return p
	}
	return ""
}

const usage = `Usage: gorustc [OPTIONS] INPUT

gorustc is a Rust compiler on the Go compiler backend. It accepts rustc's
command line (see rustc --help) for the target ` + TargetTuple + `.

Hybrid mode: compiles without --target under cargo and compiles for other
targets are executed by the real rustc of the pinned toolchain.
Debugging: -Z gorustc-dump-graph (or GORUSTC_DUMP_GRAPH=<dir>) prints the
loaded crate graph of a final artifact as JSON instead of compiling it.
`
