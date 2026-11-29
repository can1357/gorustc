package driver

import (
	"path/filepath"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/session"
)

// The sysroot crates are the standard library and its dependencies,
// compiled from the toolchain's rust-src component like any other crate.
// The table below is what cargo's `-Zbuild-std=std,panic_abort,proc_macro,
// test` passes to rustc for x86_64-unknown-linux-gnu with the features of
// the shipped sysroot (library/sysroot's default `panic-unwind`), derived
// from the Cargo.toml files and build scripts under
// $TC/lib/rustlib/src/rust/library and checked against an actual build-std
// run of the pinned toolchain:
//
//   - edition, root file, enabled features (as `feature="..."` cfgs) and
//     dependency renames (`core = { package = "rustc-std-workspace-core" }`
//     becomes the extern `core` naming the shim crate) come from the
//     Cargo.toml files and cargo's feature resolution;
//   - extra cfgs are what each build script prints for gorustc's target
//     cfg set (design §3): std's build.rs prints `backtrace_in_libstd`;
//     test's prints `enable_unstable_features` on nightly; libc's prints
//     `linux_time_bits64` for 64-bit Linux; compiler_builtins' (through
//     libm's configure.rs) prints `intrinsics_enabled`, `mem_unaligned` on
//     x86_64 and `optimizations_enabled` for opt-level ≥ 2, but not
//     `f16_enabled`/`f128_enabled` because gorustc does not set
//     `target_has_reliable_f16`/`_f128`; object's prints `core_error`;
//   - `priv` mirrors cargo's `--extern priv:` for non-public dependencies
//     (public = true in Cargo.toml marks the others);
//   - native libraries are the `#[link]` attributes of libc and unwind that
//     apply to this target (libc: util rt pthread m dl c; unwind: gcc_s),
//     which rustc passes as the default system libraries; they live here
//     until the frontend collects `#[link]` attributes itself.
//
// std is built with the features of the shipped std (library/sysroot's
// defaults as dist builds it): `backtrace` and `panic-unwind`.
//
// `backtrace` pulls in addr2line, gimli, object, miniz_oxide, adler2 and
// memchr (about 100k lines) for symbolizing backtraces. Without it std's
// bundled backtrace crate selects its no-op symbolizer and the default
// backtrace style is None, so panics lack the `note: run with
// RUST_BACKTRACE=1` line and Backtrace::capture/force_capture resolve
// nothing: observably different from rustc. It is on by default
// (DefaultStdBacktrace); `-Z gorustc-std-backtrace=no` (or
// GORUSTC_STD_BACKTRACE=0) drops it to save compile time.
//
// `panic-unwind` makes panic_unwind a dependency of std, but std never
// names it: rustc's inject_panic_runtime links exactly one panic runtime,
// panic_unwind under -C panic=unwind and panic_abort otherwise. The graph
// therefore contains panic_unwind only under -C panic=unwind (panic_abort,
// an unconditional dependency of std, is always there).

// sysrootCrate describes one crate of the sysroot.
type sysrootCrate struct {
	name    string // crate name
	pkg     string // cargo package name (CARGO_PKG_NAME)
	version string // CARGO_PKG_VERSION
	dir     string // package directory, relative to library/
	root    string // crate root, relative to dir
	edition base.Edition
	// features are enabled cargo features, cfgs extra build-script cfgs.
	features []string
	cfgs     []string
	// env holds `cargo:rustc-env` values of the build script.
	env  [][2]string
	deps []sysrootDep
	libs []string
	// backtrace marks crates only std's `backtrace` feature needs.
	backtrace bool
	// alwaysAbort marks panic_abort, always compiled with -C panic=abort.
	alwaysAbort bool
	// unwindOnly marks panic_unwind, in the graph only under
	// -C panic=unwind.
	unwindOnly bool
}

// sysrootDep is one `--extern` of a sysroot crate.
type sysrootDep struct {
	name  string // extern name
	crate string // crate name of the dependency
	priv  bool
	// backtrace marks dependencies that exist only with std's backtrace
	// feature.
	backtrace bool
}

func dep(name, crate string) sysrootDep  { return sysrootDep{name: name, crate: crate} }
func pdep(name, crate string) sysrootDep { return sysrootDep{name: name, crate: crate, priv: true} }

// sysrootCrates is topologically sorted: every crate follows its
// dependencies.
var sysrootCrates = []sysrootCrate{
	{name: "core", pkg: "core", version: "0.0.0", dir: "core", root: "src/lib.rs", edition: base.Edition2024},
	{name: "compiler_builtins", pkg: "compiler_builtins", version: "0.1.160", dir: "compiler-builtins/compiler-builtins", root: "src/lib.rs", edition: base.Edition2024,
		features: []string{"arch", "compiler-builtins", "default", "unmangled-names"},
		cfgs:     []string{"intrinsics_enabled", "mem_unaligned"},
		deps:     []sysrootDep{dep("core", "core")}},
	{name: "rustc_std_workspace_core", pkg: "rustc-std-workspace-core", version: "1.99.0", dir: "rustc-std-workspace-core", root: "lib.rs", edition: base.Edition2024,
		deps: []sysrootDep{pdep("compiler_builtins", "compiler_builtins"), dep("core", "core")}},
	{name: "alloc", pkg: "alloc", version: "0.0.0", dir: "alloc", root: "src/lib.rs", edition: base.Edition2024,
		deps: []sysrootDep{pdep("compiler_builtins", "compiler_builtins"), dep("core", "core")}},
	{name: "adler2", pkg: "adler2", version: "2.0.1", dir: "vendor/adler2-2.0.1", root: "src/lib.rs", edition: base.Edition2021, backtrace: true,
		features: []string{"core", "rustc-dep-of-std"},
		deps:     []sysrootDep{dep("core", "rustc_std_workspace_core")}},
	{name: "libc", pkg: "libc", version: "0.2.191", dir: "vendor/libc-0.2.191", root: "src/lib.rs", edition: base.Edition2021,
		features: []string{"align", "rustc-dep-of-std", "rustc-std-workspace-core"},
		cfgs:     []string{"linux_time_bits64"},
		deps:     []sysrootDep{dep("rustc_std_workspace_core", "rustc_std_workspace_core")},
		libs:     []string{"util", "rt", "pthread", "m", "dl", "c"}},
	{name: "memchr", pkg: "memchr", version: "2.8.3", dir: "vendor/memchr-2.8.3", root: "src/lib.rs", edition: base.Edition2021, backtrace: true,
		features: []string{"core", "rustc-dep-of-std"},
		deps:     []sysrootDep{dep("core", "rustc_std_workspace_core")}},
	{name: "rustc_demangle", pkg: "rustc-demangle", version: "0.1.28", dir: "vendor/rustc-demangle-0.1.28", root: "src/lib.rs", edition: base.Edition2015,
		features: []string{"core", "rustc-dep-of-std"},
		deps:     []sysrootDep{dep("core", "rustc_std_workspace_core")}},
	{name: "cfg_if", pkg: "cfg-if", version: "1.0.4", dir: "vendor/cfg-if-1.0.4", root: "src/lib.rs", edition: base.Edition2018,
		features: []string{"core", "rustc-dep-of-std"},
		deps:     []sysrootDep{dep("core", "rustc_std_workspace_core")}},
	{name: "rustc_literal_escaper", pkg: "rustc-literal-escaper", version: "0.0.8", dir: "vendor/rustc-literal-escaper-0.0.8", root: "src/lib.rs", edition: base.Edition2021,
		features: []string{"rustc-dep-of-std"},
		deps:     []sysrootDep{dep("core", "rustc_std_workspace_core")}},
	{name: "unwind", pkg: "unwind", version: "0.0.0", dir: "unwind", root: "src/lib.rs", edition: base.Edition2024,
		deps: []sysrootDep{dep("libc", "libc"), dep("core", "rustc_std_workspace_core")},
		libs: []string{"gcc_s"}},
	{name: "rustc_std_workspace_alloc", pkg: "rustc-std-workspace-alloc", version: "1.99.0", dir: "rustc-std-workspace-alloc", root: "lib.rs", edition: base.Edition2024,
		deps: []sysrootDep{dep("alloc", "alloc")}},
	{name: "panic_unwind", pkg: "panic_unwind", version: "0.0.0", dir: "panic_unwind", root: "src/lib.rs", edition: base.Edition2024, unwindOnly: true,
		deps: []sysrootDep{dep("alloc", "alloc"), dep("libc", "libc"), dep("core", "rustc_std_workspace_core"), dep("unwind", "unwind")}},
	{name: "panic_abort", pkg: "panic_abort", version: "0.0.0", dir: "panic_abort", root: "src/lib.rs", edition: base.Edition2024, alwaysAbort: true,
		deps: []sysrootDep{dep("alloc", "alloc"), dep("core", "rustc_std_workspace_core")}},
	{name: "std_detect", pkg: "std_detect", version: "0.1.5", dir: "std_detect", root: "src/lib.rs", edition: base.Edition2024,
		deps: []sysrootDep{dep("libc", "libc"), dep("alloc", "rustc_std_workspace_alloc"), dep("core", "rustc_std_workspace_core")}},
	{name: "hashbrown", pkg: "hashbrown", version: "0.17.1", dir: "vendor/hashbrown-0.17.1", root: "src/lib.rs", edition: base.Edition2024,
		features: []string{"alloc", "core", "nightly", "rustc-dep-of-std", "rustc-internal-api"},
		deps:     []sysrootDep{dep("alloc", "rustc_std_workspace_alloc"), dep("core", "rustc_std_workspace_core")}},
	{name: "object", pkg: "object", version: "0.39.1", dir: "vendor/object-0.39.1", root: "src/lib.rs", edition: base.Edition2018, backtrace: true,
		features: []string{"alloc", "archive", "coff", "core", "elf", "macho", "pe", "read_core", "rustc-dep-of-std", "unaligned", "xcoff"},
		cfgs:     []string{"core_error"},
		deps:     []sysrootDep{dep("memchr", "memchr"), dep("alloc", "rustc_std_workspace_alloc"), dep("core", "rustc_std_workspace_core")}},
	{name: "miniz_oxide", pkg: "miniz_oxide", version: "0.9.1", dir: "vendor/miniz_oxide-0.9.1", root: "src/lib.rs", edition: base.Edition2021, backtrace: true,
		features: []string{"alloc", "core", "rustc-dep-of-std"},
		deps:     []sysrootDep{dep("adler2", "adler2"), dep("alloc", "rustc_std_workspace_alloc"), dep("core", "rustc_std_workspace_core")}},
	{name: "gimli", pkg: "gimli", version: "0.34.0", dir: "vendor/gimli-0.34.0", root: "src/lib.rs", edition: base.Edition2024, backtrace: true,
		features: []string{"read", "read-core", "rustc-dep-of-std"},
		deps:     []sysrootDep{dep("alloc", "rustc_std_workspace_alloc"), dep("core", "rustc_std_workspace_core")}},
	{name: "addr2line", pkg: "addr2line", version: "0.27.1", dir: "vendor/addr2line-0.27.1", root: "src/lib.rs", edition: base.Edition2018, backtrace: true,
		features: []string{"alloc", "core", "rustc-dep-of-std"},
		deps:     []sysrootDep{dep("gimli", "gimli"), dep("alloc", "rustc_std_workspace_alloc"), dep("core", "rustc_std_workspace_core")}},
	{name: "std", pkg: "std", version: "0.0.0", dir: "std", root: "src/lib.rs", edition: base.Edition2024,
		features: []string{"panic-unwind"},
		cfgs:     []string{"backtrace_in_libstd"},
		env:      [][2]string{{"STD_ENV_ARCH", "x86_64"}},
		deps: []sysrootDep{
			{name: "addr2line", crate: "addr2line", priv: true, backtrace: true},
			dep("alloc", "alloc"),
			pdep("cfg_if", "cfg_if"),
			dep("core", "core"),
			pdep("hashbrown", "hashbrown"),
			dep("libc", "libc"),
			{name: "miniz_oxide", crate: "miniz_oxide", priv: true, backtrace: true},
			{name: "object", crate: "object", priv: true, backtrace: true},
			pdep("panic_abort", "panic_abort"),
			pdep("panic_unwind", "panic_unwind"),
			pdep("rustc_demangle", "rustc_demangle"),
			dep("std_detect", "std_detect"),
			pdep("unwind", "unwind"),
		}},
	{name: "rustc_std_workspace_std", pkg: "rustc-std-workspace-std", version: "1.99.0", dir: "rustc-std-workspace-std", root: "lib.rs", edition: base.Edition2024,
		deps: []sysrootDep{dep("std", "std")}},
	{name: "proc_macro", pkg: "proc_macro", version: "0.0.0", dir: "proc_macro", root: "src/lib.rs", edition: base.Edition2024,
		features: []string{"default", "rustc-dep-of-std"},
		deps:     []sysrootDep{dep("core", "core"), dep("rustc_literal_escaper", "rustc_literal_escaper"), dep("std", "std")}},
	{name: "getopts", pkg: "getopts", version: "0.2.24", dir: "vendor/getopts-0.2.24", root: "src/lib.rs", edition: base.Edition2021,
		features: []string{"core", "rustc-dep-of-std", "std"},
		deps:     []sysrootDep{dep("core", "rustc_std_workspace_core"), dep("std", "rustc_std_workspace_std")}},
	{name: "test", pkg: "test", version: "0.0.0", dir: "test", root: "src/lib.rs", edition: base.Edition2024,
		cfgs: []string{"enable_unstable_features"},
		deps: []sysrootDep{dep("core", "core"), pdep("getopts", "getopts"), pdep("libc", "libc"), dep("std", "std")}},
}

// virtualLibraryDir is where the shipped standard library's paths point:
// it was built with library/ remapped there.
const virtualLibraryDir = "/rustc/" + rustcCommit + "/library"

// vendorRegistryDir is where the shipped standard library's vendored
// dependencies point: they were built by cargo from crates.io sources with
// trim-paths, which remaps the registry source directory to
// /cargo/registry/<hash of the crates.io source id>.
const vendorRegistryDir = "/cargo/registry/25cdd57fae9f0462"

// sysrootRemap is the `--remap-path-prefix` a sysroot crate gets so that
// file!(), panic locations and spans read as in the shipped standard
// library (checked against panics of binaries built by the pinned rustc
// and the paths stored in its rlibs):
// /rustc/<commit>/library/core/src/option.rs for library crates,
// /cargo/registry/25cdd57fae9f0462/hashbrown-0.17.1/src/raw.rs for
// vendored ones.
func sysrootRemap(libDir string, sc *sysrootCrate) []session.RemapPrefix {
	if pkg, ok := strings.CutPrefix(sc.dir, "vendor/"); ok {
		return []session.RemapPrefix{{From: filepath.Join(libDir, "vendor", pkg), To: vendorRegistryDir + "/" + pkg}}
	}
	return []session.RemapPrefix{{From: libDir, To: virtualLibraryDir}}
}

// DefaultStdBacktrace reports whether std gets its `backtrace` feature
// without `-Z gorustc-std-backtrace`; see the comment above sysrootCrate.
const DefaultStdBacktrace = true

// stdBacktraceFeatures are the std features `backtrace` enables.
var stdBacktraceFeatures = []string{"addr2line", "backtrace", "miniz_oxide", "object"}

// sysrootOptions are the options sysroot crates are compiled with: those of
// the final artifact for optimisation, and the shipped sysroot's (release,
// no debug assertions or overflow checks, panic=unwind) otherwise. panic is
// the final strategy; it selects the panic runtime crate.
type sysrootOptions struct {
	libDir    string
	optLevel  int
	optSize   uint8 // Crate.OptSize
	panic     session.PanicStrategy
	backtrace bool
	// threadLocal is the graph-wide target_thread_local setting.
	threadLocal bool
}

// buildSysroot returns the sysroot crates as graph crates numbered from 0,
// in table order, with their externs resolved among themselves.
func buildSysroot(o sysrootOptions) []*session.Crate {
	byName := map[string]base.CrateNum{}
	var out []*session.Crate
	for i := range sysrootCrates {
		sc := &sysrootCrates[i]
		if (sc.backtrace && !o.backtrace) || (sc.unwindOnly && o.panic != session.PanicUnwind) {
			continue
		}
		dir := filepath.Join(o.libDir, sc.dir)
		// Like the shipped std, sysroot crates are compiled with
		// panic=unwind whatever the final strategy; panic_abort is always
		// compiled with panic=abort. o.panic only selects the panic
		// runtime crate.
		panic := session.PanicUnwind
		if sc.alwaysAbort {
			panic = session.PanicAbort
		}
		atoms := targetCfg(cfgOptions{panic: panic, threadLocal: o.threadLocal})
		features := sc.features
		if sc.name == "std" && o.backtrace {
			features = append(append([]string(nil), features...), stdBacktraceFeatures...)
		}
		for _, f := range features {
			atoms = append(atoms, session.Cfg{Name: "feature", Value: f, HasValue: true})
		}
		for _, c := range sc.cfgs {
			atoms = append(atoms, session.Cfg{Name: c})
		}
		if sc.name == "compiler_builtins" && o.optLevel >= 2 {
			atoms = append(atoms, session.Cfg{Name: "optimizations_enabled"})
		}
		env := map[string]string{
			"CARGO_PKG_NAME":     sc.pkg,
			"CARGO_CRATE_NAME":   sc.name,
			"CARGO_PKG_VERSION":  sc.version,
			"CARGO_MANIFEST_DIR": dir,
		}
		for _, kv := range sc.env {
			env[kv[0]] = kv[1]
		}
		c := &session.Crate{
			Num:             base.CrateNum(len(out)),
			Name:            sc.name,
			RootFile:        filepath.Join(dir, sc.root),
			RootFileName:    filepath.Join(dir, sc.root),
			RemapPathPrefix: sysrootRemap(o.libDir, sc),
			Edition:         sc.edition,
			Cfg:             session.NewCfgSet(atoms...),
			Env:             env,
			WorkDir:         dir,
			Types:           []session.CrateType{session.CrateRlib},
			IsSysroot:       true,
			StableID:        stableCrateID(sc.name, false, []string{"gorustc-sysroot"}),
			OptLevel:        o.optLevel,
			OptSize:         o.optSize,
		}
		for _, d := range sc.deps {
			if _, ok := byName[d.crate]; !ok && ((d.backtrace && !o.backtrace) || d.crate == "panic_unwind") {
				// Optional dependency left out of this graph.
				continue
			}
			n, ok := byName[d.crate]
			if !ok {
				base.Bugf("sysroot table: %s depends on %s, which precedes it or is missing", sc.name, d.crate)
			}
			c.Externs = append(c.Externs, session.Extern{Name: d.name, Crate: n, Private: d.priv})
		}
		for _, l := range sc.libs {
			c.NativeLibs = append(c.NativeLibs, session.NativeLib{Name: l})
		}
		if !strings.HasPrefix(sc.dir, "vendor/") {
			c.VirtualSourceDir = virtualLibraryDir
		}
		byName[sc.name] = c.Num
		out = append(out, c)
	}
	return out
}
