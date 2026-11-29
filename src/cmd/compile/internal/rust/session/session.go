// Package session describes one compilation: the crate graph being compiled
// as a whole program, per-crate configuration, and the options of the final
// artifact.
//
// The driver builds a [Session] from the rustc-style command line and the
// crate manifests cargo left behind; every later stage reads it through
// middle.Ctxt. It is plain data: no stage logic belongs here.
package session

import (
	"path/filepath"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/cache"
)

// CrateType is a rustc `--crate-type`.
type CrateType uint8

const (
	CrateBin CrateType = iota
	CrateRlib
	CrateDylib
	CrateCdylib
	CrateStaticlib
	CrateProcMacro
)

// LinkStdMode is how a final artifact links the standard library.
type LinkStdMode uint8

const (
	// LinkStdStatic copies the std code the artifact uses into it.
	LinkStdStatic LinkStdMode = iota
	// LinkStdDynamic links against the sysroot image's libstd-<key>.so
	// (DT_NEEDED plus an absolute RUNPATH); the allocator shim and the
	// panic runtime stay in the artifact.
	LinkStdDynamic
)

func (m LinkStdMode) String() string {
	if m == LinkStdDynamic {
		return "dynamic"
	}
	return "static"
}

// PanicStrategy is the value of `-C panic`.
type PanicStrategy uint8

const (
	PanicAbort PanicStrategy = iota
	PanicUnwind
)

// Cfg is one configuration predicate atom: `unix` (HasValue false) or
// `feature = "std"` (HasValue true).
type Cfg struct {
	Name     string
	Value    string
	HasValue bool
}

// CfgSet is the set of cfg atoms that hold for a crate.
type CfgSet struct {
	atoms map[Cfg]struct{}
}

// NewCfgSet returns a set holding atoms.
func NewCfgSet(atoms ...Cfg) *CfgSet {
	s := &CfgSet{atoms: make(map[Cfg]struct{}, len(atoms))}
	for _, a := range atoms {
		s.atoms[a] = struct{}{}
	}
	return s
}

// Add inserts an atom. It must not be called once the set is shared.
func (s *CfgSet) Add(c Cfg) { s.atoms[c] = struct{}{} }

// HasName reports whether the bare atom `name` holds.
func (s *CfgSet) HasName(name string) bool {
	_, ok := s.atoms[Cfg{Name: name}]
	return ok
}

// HasKeyValue reports whether `name = "value"` holds.
func (s *CfgSet) HasKeyValue(name, value string) bool {
	_, ok := s.atoms[Cfg{Name: name, Value: value, HasValue: true}]
	return ok
}

// Atoms returns all atoms in unspecified order.
func (s *CfgSet) Atoms() []Cfg {
	out := make([]Cfg, 0, len(s.atoms))
	for a := range s.atoms {
		out = append(out, a)
	}
	return out
}

// Extern is one entry of a crate's extern prelude: a `--extern name=path`
// flag or an implicitly injected sysroot crate.
type Extern struct {
	// Name is the name the dependency is referred to by in the dependent
	// crate (after cargo renaming).
	Name string
	// Crate is the dependency.
	Crate base.CrateNum
	// NoPrelude excludes the crate from the extern prelude (`--extern
	// noprelude:name`); it is then reachable only through `extern crate`.
	NoPrelude bool
	// Private marks a private dependency (`--extern priv:name`). It only
	// matters for lints, which gorustc does not run; kept for fidelity.
	Private bool
	// Implicit marks an entry the driver added to emulate rustc's sysroot
	// lookup rather than a `--extern` flag: every crate of the sysroot
	// (alloc, proc_macro, test, and also libc, hashbrown, ... which rustc
	// ships as rlibs and finds for `extern crate libc;` under
	// `#![feature(rustc_private)]`). Implicit entries always have NoPrelude
	// set: rustc finds them only through `extern crate`. Name resolution additionally puts the implicit `core`
	// into the extern prelude unless the crate root has `#![no_core]`, and
	// the implicit `std` unless it has `#![no_core]` or `#![no_std]`
	// (rustc_resolve's extern prelude initialisation). An explicit `--extern`
	// of the same name always takes precedence; the driver then omits the
	// implicit entry.
	Implicit bool
}

// RemapPrefix is one `--remap-path-prefix FROM=TO` pair. Paths that start
// with From are rewritten to start with To wherever rustc would remap them
// (file!(), panic locations, debuginfo), subject to the crate's
// RemapPathScope.
type RemapPrefix struct {
	From, To string
}

// Crate is everything known about one crate of the graph before parsing.
type Crate struct {
	Num base.CrateNum
	// Name is the crate name as it appears in paths (`-` already mapped
	// to `_`).
	Name string
	// RootFile is the absolute path of the crate root (lib.rs / main.rs).
	RootFile string
	// RootFileName is the crate root as written on the rustc command line
	// (relative to WorkDir or absolute). rustc names source files by this
	// spelling in file!(), panic locations, closure/span printing and
	// diagnostics; see DisplayPath and FileName.
	RootFileName string
	Edition      base.Edition
	// Cfg is the complete cfg set: target cfgs plus this crate's `--cfg`
	// flags (features).
	Cfg *CfgSet
	// Externs lists direct dependencies, sysroot crates included.
	Externs []Extern
	// Env is the environment rustc was invoked with for this crate; `env!`,
	// `option_env!` and `include!(concat!(env!("OUT_DIR"), ..))` read it.
	Env map[string]string
	// WorkDir is the directory rustc was invoked in; relative paths the
	// crate mentions resolve against it.
	WorkDir string
	Types   []CrateType
	// IsSysroot marks crates gorustc injected from the Rust source tree
	// (core, alloc, std and their dependencies).
	IsSysroot bool
	// Test marks the root crate of a `--test` build: it is compiled with
	// cfg(test) and the test harness replaces its `main`.
	Test bool
	// ProcMacroDylib is the host shared object of a proc-macro crate
	// compiled by real rustc (hybrid mode); empty otherwise.
	ProcMacroDylib string
	// StableID disambiguates crates of the same name (from `-C metadata`);
	// it feeds symbol names and TypeId.
	StableID uint64
	// InterfaceHash is the interface hash from the crate's metadata
	// header (zero for crates compiled from source in this process); the
	// front-end state of dependents is valid while it is unchanged.
	InterfaceHash [32]byte

	OptLevel int
	// OptSize distinguishes -C opt-level=s (1) and z (2), which count as
	// OptLevel 2; 0 otherwise.
	OptSize         uint8
	DebugAssertions bool
	OverflowChecks  bool
	// UbChecks is the crate's Session::ub_checks(): -Z ub-checks, else
	// debug assertions. It gates cfg(ub_checks) and the MIR UB-check passes.
	UbChecks bool
	// TargetCfgStamp fingerprints the graph-wide configuration the crate
	// is compiled under (target cfg set, std backtrace, configuration
	// epoch; driver's targetCfgStamp). Every crate of a session has the
	// session's value: crates compiled under another one are rejected as
	// stale when the graph is loaded. Metadata headers record it.
	TargetCfgStamp uint64
	// MirOptions overrides Session.Opts.MirOptions for this crate; nil means
	// the session's. The driver leaves it nil for every crate: bootstrap's
	// std flags (-Zinline-mir ...) are not reproduced because compile speed
	// matters more than the speed of gorustc's output (design §8.0).
	MirOptions *MirOptions
	// ContractChecks is Session::contract_checks() (`-Z contract-checks`,
	// default off): whether `#[requires]`/`#[ensures]` contracts are checked
	// at run time; it also sets cfg(contract_checks). Dependency crates
	// carry the value they were compiled with; sysroot crates have it off.
	ContractChecks bool

	// Metadata is the path of the crate's metadata (.rmeta, or an .rlib
	// holding it) when the crate is to be loaded from metadata instead of
	// compiled from source in this session; empty otherwise. Sysroot crates
	// point into the on-disk sysroot cache once a sysroot builder is
	// registered.
	Metadata string
	// Artifact is the file the crate was loaded from: a gorustc manifest
	// (.rlib/.rmeta) or, for a proc macro in hybrid mode, the host .so. It is
	// empty for the root crate and for sysroot crates.
	Artifact string
	// NativeLibs are the crate's own `-l` flags (typically emitted by its
	// build script), in command-line order. Static libraries carry the
	// archive path resolved when the crate was compiled, as rustc bundles
	// them into the rlib at that point.
	NativeLibs []NativeLib
	// LinkSearch holds the crate's `-L native=`/`-L all=`/`-L framework=`
	// directories (absolute).
	LinkSearch []string
	// RemapPathPrefix is the crate's `--remap-path-prefix` list in flag
	// order; rustc applies the last matching entry.
	RemapPathPrefix []RemapPrefix
	// RemapPathScope is the value of `--remap-path-scope` ("" means rustc's
	// default, all scopes); see ParseRemapScope.
	RemapPathScope string
	// VirtualSourceDir is set on the standard library's own crates (not its
	// vendored dependencies) to the virtual directory their paths are
	// remapped to, `/rustc/<commit>/library`; see ImportedFileName.
	VirtualSourceDir string
}

// DisplayPath returns rustc's local name of the crate's source file at
// absolute path abs: the spelling rustc's source map holds before
// `--remap-path-prefix` (FileName applies that): files under the root file's
// directory are spelled relative to the root file's spelling, so a crate
// whose root was given as `src/lib.rs` names `/wd/src/a/b.rs` as
// `src/a/b.rs`; every other file keeps its absolute path. Unlike rustc,
// `..` components a `#[path]` attribute introduces are not preserved.
func (c *Crate) DisplayPath(abs string) string {
	if c.RootFileName == "" || c.RootFileName == c.RootFile {
		return abs
	}
	if abs == c.RootFile {
		return c.RootFileName
	}
	dir := filepath.Dir(c.RootFile)
	rel, err := filepath.Rel(dir, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) {
		return abs
	}
	return filepath.Join(filepath.Dir(c.RootFileName), rel)
}

// IsProcMacro reports whether the crate is a proc-macro crate.
func (c *Crate) IsProcMacro() bool {
	for _, t := range c.Types {
		if t == CrateProcMacro {
			return true
		}
	}
	return false
}

// Graph is the whole-program crate graph.
type Graph struct {
	// Crates is indexed by CrateNum and topologically sorted: every crate
	// comes after all of its dependencies.
	Crates []*Crate
	// Root is the crate whose artifact is being produced.
	Root base.CrateNum
}

// Crate returns the crate numbered n.
func (g *Graph) Crate(n base.CrateNum) *Crate { return g.Crates[n] }

// NativeLib is a `-l` link directive.
type NativeLib struct {
	// Kind is "dylib", "static", "framework" or "" (unspecified).
	Kind string
	Name string
	// Verbatim is the `+verbatim` modifier: Name is the exact file name.
	Verbatim bool
	// WholeArchive is the `+whole-archive` modifier (static only).
	WholeArchive bool
	// NoBundle is the `-bundle` modifier (static only): the archive is not
	// bundled into the rlib and must be found again at final link time.
	NoBundle bool
	// NoAsNeeded is the `-as-needed` modifier (dylib only).
	NoAsNeeded bool
	// Path is the resolved archive of a bundled static library; empty for
	// libraries the linker looks up by name.
	Path string
}

// Options are the settings of the final artifact.
type Options struct {
	// Output is the path of the artifact to write.
	Output string
	Kind   CrateType
	Panic  PanicStrategy
	// LinkSearch holds `-L` directories, LinkArgs raw `-C link-arg` values,
	// NativeLibs the `-l` directives, all accumulated over the graph.
	LinkSearch []string
	LinkArgs   []string
	NativeLibs []NativeLib
	// Metadata, when non-nil, receives the root crate's encoded metadata.
	// The pipeline calls it once, after the root's eager phase, the
	// lowering of every owner and the crate tables, and before any code
	// generation; the driver then writes dep-info, the .rmeta (cargo's
	// pipelining starts dependents on its notification) and the .rlib.
	Metadata func(rmeta []byte) error
	// MetadataOnly is set for a pure library compile (or `cargo check`):
	// the pipeline returns right after calling Metadata, with no codegen or
	// link. When false and Metadata is set (a lib+cdylib invocation), the
	// final artifact is compiled from the same state afterwards.
	MetadataOnly bool
	// Jobs bounds parallelism; 0 means GOMAXPROCS.
	Jobs int

	// OptLevel is the final artifact's `-C opt-level` (0-3; "s" and "z"
	// count as 2 with OptSize set).
	OptLevel int
	OptSize  bool
	// OptimizeSSA is `-Z gorustc-ssa-opt` (or GORUSTC_SSA_OPT=1): run Go's
	// optimizing SSA passes (backend.Options.OptimizeSSA).
	OptimizeSSA bool
	// MirOptions are the MIR optimisation `-Z` options (embedded, so
	// sess.Opts.MirOptLevel etc. work).
	MirOptions
	// DebugInfo is the `-C debuginfo` level: 0 none, 1 line tables or
	// limited, 2 full.
	DebugInfo int
	// Strip is the `-C strip` value: "none", "debuginfo" or "symbols".
	Strip string
	// Linker is the `-C linker` program; empty selects `cc`.
	Linker string
	// IncrementalLink asks the in-process linker to keep link state
	// (<Output>.gorustc-link) and patch the previous output in place
	// (dev and test profiles: opt-level 0; GORUSTC_LINK_INCREMENTAL=0
	// turns it off).
	IncrementalLink bool
	// ExternalLinker, when non-empty, says why the link runs the external
	// Linker program instead of gorustc's in-process linker (e.g.
	// "-Z gorustc-linker=cc"); empty selects the in-process linker.
	ExternalLinker string
	// DefaultLinkerLibraries is `-C default-linker-libraries`: when false the
	// link line carries `-nodefaultlibs` as rustc's does.
	DefaultLinkerLibraries bool
	// ExportedSymbols lists the symbol names a cdylib exports. The pipeline
	// fills it before calling the linker; everything else is hidden by a
	// version script.
	ExportedSymbols []string
	// PrintLinkArgs and PrintNativeStaticLibs are the `--print link-args`
	// and `--print native-static-libs` requests, honoured while linking.
	PrintLinkArgs         bool
	PrintNativeStaticLibs bool
	// Test is `--test`: the root crate is compiled with cfg(test) into a
	// test-harness executable (Kind is CrateBin).
	Test bool
	// PanicAbortTests is set for a test build with -C panic=abort and
	// -Z panic-abort-tests: the harness runs each test in a subprocess
	// (rustc's panic=abort test runner; the generator's panicUnwinds flag
	// is its negation). Without -Z panic-abort-tests a panic=abort test
	// build is an error, as in rustc.
	PanicAbortTests bool
	// Unpretty is the `-Z unpretty` mode ("" when not requested).
	Unpretty string
	// ZFlags holds every `-Z` option as given, keyed by name with `_`
	// normalised to `-`; a flag without `=value` maps to "". Later
	// occurrences override earlier ones.
	ZFlags map[string]string
	// ProcMacroServer is the proc-macro server executable that runs host
	// proc-macro shared objects in hybrid mode
	// (<toolchain>/libexec/rust-analyzer-proc-macro-srv); empty if the
	// toolchain does not ship it.
	ProcMacroServer string
	// LinkStd selects how the final artifact gets the standard library
	// (perf-design §3.2): statically, or dynamically against the sysroot
	// image's libstd-<key>.so. The pipeline links a `#![no_std]` or
	// `#![no_core]` root statically whatever this says.
	LinkStd LinkStdMode
	// StdImage and StdImageExports are, under LinkStdDynamic, the
	// absolute paths of the sysroot image's libstd-<key>.so and of its
	// export list (sorted symbol names, one per line; read with
	// driver.OpenImageExports).
	StdImage, StdImageExports string
	// Cache configures the cross-build caches.
	Cache CacheOptions
	// Incr is GORUSTC_INCR=off|on|verify (default off).
	Incr IncrMode
	// FrontEndState is `-Z gorustc-fe-state`: keep the root crate's
	// front-end state (<crate>-<stable id>-<options hash>.gfe beside the
	// output, frontend-design §3.1) and reuse it.
	FrontEndState bool
	// DumpHirHashes is GORUSTC_DUMP_HIR_HASHES=<file>: append the root
	// crate's owner content hashes to file after analysis.
	DumpHirHashes string
	// DumpCrateTables is GORUSTC_DUMP_CRATE_TABLES=<file>: append the root
	// crate's item-level tables (id-free text) to file after analysis.
	DumpCrateTables string
	// FrontEndVerify is GORUSTC_FE_VERIFY=1: every compile that reuses
	// front-end state also runs from scratch and compares.
	FrontEndVerify bool
	// CacheKey hashes everything outside an item's own inputs that can
	// change the code generated for it: compiler build id, target cfg
	// stamp and the final artifact's codegen options. Every cache key
	// includes it.
	CacheKey [32]byte
	// TempDir is a scratch directory for objects and linker inputs that the
	// driver removes when the compilation ends.
	TempDir string
}

// Session is one whole-program compilation.
type Session struct {
	Opts    Options
	Graph   *Graph
	Sources *base.SourceMap
	Diag    *base.Handler
	// Timings records per-phase wall time and allocation for
	// `-Z gorustc-time-passes`; nil (recording nothing) otherwise. Stages
	// wrap phases in `defer sess.Timings.Start("name")()`.
	Timings *Timings
	// DepInfo is what the root crate's compilation read (set by the
	// pipeline after the root's expansion); the driver writes dep-info
	// from it.
	DepInfo *DepInfo
	// Store is the cross-build cache store (Opts.Cache.Dir), opened by the
	// driver and closed when the compilation ends; nil when the caches
	// are off.
	Store *cache.Store
	// CacheVerified counts verified hits under CacheVerify (nil
	// otherwise).
	CacheVerified *CacheVerified
	// BuildID is the compiler build id (SHA-256 of the gorustc executable,
	// driver.BuildID); metadata headers record it.
	BuildID [32]byte
}
