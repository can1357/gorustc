package driver

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"cmd/compile/internal/rust/builtinmac"
	"cmd/compile/internal/rust/session"
)

// TargetTuple is the one target gorustc compiles for (design §3).
const TargetTuple = "x86_64-unknown-linux-gnu"

// Identity of the pinned rustc toolchain gorustc emulates. Cargo keys
// nightly feature gating and fingerprints on `rustc -vV`, and build scripts
// (rustc_version, version_check, autocfg, rustversion) parse it, so gorustc
// reports exactly the release, commit and host of the toolchain whose std
// sources it compiles.
const (
	toolchainName    = "nightly-2026-11-08-x86_64-unknown-linux-gnu"
	rustcRelease     = builtinmac.RustcRelease
	rustcCommit      = "f5cedb83a788ea9581097abc36a2a8503a7f541c"
	rustcShortCommit = "f5cedb83a"
	rustcDate        = "2026-11-07"
	rustcLLVM        = "23.1.5"
)

// shortVersion is `rustc --version` byte for byte; tools split it on spaces.
const shortVersion = "rustc " + rustcRelease + " (" + rustcShortCommit + " " + rustcDate + ")"

// writeVersion prints `-V` / `-vV` like rustc_driver's
// version_at_macro_invocation. The first line of `-vV` names gorustc; every
// `key: value` line is the real toolchain's, followed by gorustc's own
// `gorustc-build: <BuildID>` line, which makes cargo's rustc fingerprint
// change with the compiler binary. RUSTC_OVERRIDE_VERSION_STRING replaces
// version and release, as in rustc (the first line is then exactly
// `rustc <override>`).
func writeVersion(w io.Writer, verbose bool, getenv func(string) (string, bool)) {
	version, release := shortVersion[len("rustc "):]+" (gorustc)", rustcRelease
	if !verbose {
		version = shortVersion[len("rustc "):]
	}
	if v, ok := getenv("RUSTC_OVERRIDE_VERSION_STRING"); ok {
		version, release = v, v
	}
	fmt.Fprintf(w, "rustc %s\n", version)
	if !verbose {
		return
	}
	id := BuildID()
	fmt.Fprintf(w, "binary: rustc\ncommit-hash: %s\ncommit-date: %s\nhost: %s\nrelease: %s\nLLVM version: %s\ngorustc-build: %s\n",
		rustcCommit, rustcDate, TargetTuple, release, rustcLLVM, hex.EncodeToString(id[:]))
}

// toolchainDir returns the root of the pinned rustup toolchain: the real
// rustc used in hybrid mode and the std sources compiled as sysroot crates
// live there. GORUSTC_TOOLCHAIN overrides it; otherwise it is
// $RUSTUP_HOME/toolchains/<pinned> (RUSTUP_HOME defaulting to ~/.rustup).
func toolchainDir() string {
	if d := os.Getenv("GORUSTC_TOOLCHAIN"); d != "" {
		return d
	}
	home := os.Getenv("RUSTUP_HOME")
	if home == "" {
		h, _ := os.UserHomeDir()
		home = filepath.Join(h, ".rustup")
	}
	return filepath.Join(home, "toolchains", toolchainName)
}

// realRustc is the path of the real rustc of the pinned toolchain.
func realRustc() string { return filepath.Join(toolchainDir(), "bin", "rustc") }

// libraryDir is the std source tree ("library/") under a sysroot.
func libraryDir(sysroot string) string {
	return filepath.Join(sysroot, "lib", "rustlib", "src", "rust", "library")
}

// cfgOptions are the compiler options that feed rustc's non-target cfgs
// (rustc_session::config::cfg::default_configuration).
type cfgOptions struct {
	debugAssertions bool
	overflowChecks  bool
	ubChecks        bool
	contractChecks  bool
	panic           session.PanicStrategy
	procMacro       bool
	test            bool
	// threadLocal adds target_thread_local (see DefaultTargetThreadLocal).
	threadLocal bool
}

// DefaultTargetThreadLocal reports whether gorustc's target cfg includes
// `target_thread_local` without `-Z gorustc-target-thread-local`. With it,
// std and crates use `#[thread_local]` statics (native ELF TLS) instead of
// the pthread-key fallback, as under rustc (design §3). Code generation
// supports native TLS; `-Z gorustc-target-thread-local=no` (or
// GORUSTC_TARGET_THREAD_LOCAL=0) turns it off.
const DefaultTargetThreadLocal = true

// targetCfgStamp fingerprints the graph-wide configuration a crate was
// compiled under: the target part of the cfg set (what `--print cfg`
// reports independently of per-crate options) and whether std has its
// `backtrace` feature. Manifests record it, so a crate compiled under
// another configuration (an older gorustc, or another
// -Z gorustc-target-thread-local / -Z gorustc-std-backtrace setting; its
// build script saw other CARGO_CFG_* values) is detected instead of being
// mixed into the graph.
func targetCfgStamp(threadLocal, stdBacktrace bool) uint64 {
	h := sha256.New()
	// The epoch names semantics changes that make older manifests unusable
	// even when every switch matches: unwind became the default panic
	// strategy (manifests of crates compiled without -C panic recorded
	// abort) and sysroot crates got cfg(panic = "unwind").
	h.Write([]byte("epoch=panic-unwind-default\n"))
	if stdBacktrace {
		h.Write([]byte("std-backtrace\n"))
	}
	for _, l := range sortedCfgLines(targetCfg(cfgOptions{threadLocal: threadLocal})) {
		if strings.HasPrefix(l, "panic=") {
			continue
		}
		h.Write([]byte(l))
		h.Write([]byte{'\n'})
	}
	return binary.LittleEndian.Uint64(h.Sum(nil))
}

// targetCfg returns the cfg atoms of a crate compiled for TargetTuple with
// opts. The target part is gorustc's own definition (design §3), not
// rustc's: no target_feature, target_thread_local only when enabled
// (DefaultTargetThreadLocal), no 128-bit atomics and
// no target_has_reliable_f16/f128. The option part follows rustc's
// default_configuration on a nightly compiler.
func targetCfg(opts cfgOptions) []session.Cfg {
	kv := func(k, v string) session.Cfg { return session.Cfg{Name: k, Value: v, HasValue: true} }
	name := func(k string) session.Cfg { return session.Cfg{Name: k} }
	c := []session.Cfg{
		kv("fmt_debug", "full"),
		kv("relocation_model", "pic"),
		kv("target_abi", ""),
		kv("target_arch", "x86_64"),
		kv("target_endian", "little"),
		kv("target_env", "gnu"),
		kv("target_family", "unix"),
		name("unix"),
		kv("target_object_format", "elf"),
		kv("target_os", "linux"),
		kv("target_pointer_width", "64"),
		kv("target_vendor", "unknown"),
		name("target_has_threads"),
		name("target_has_atomic"),
		name("target_has_atomic_load_store"),
	}
	if opts.threadLocal {
		c = append(c, name("target_thread_local"))
	}
	for _, w := range []string{"8", "16", "32", "64", "ptr"} {
		c = append(c,
			kv("target_has_atomic", w),
			kv("target_has_atomic_load_store", w),
			kv("target_has_atomic_primitive_alignment", w))
	}
	if opts.debugAssertions {
		c = append(c, name("debug_assertions"))
	}
	if opts.overflowChecks {
		c = append(c, name("overflow_checks"))
	}
	if opts.contractChecks {
		c = append(c, name("contract_checks"))
	}
	if opts.ubChecks {
		c = append(c, name("ub_checks"))
	}
	if opts.panic == session.PanicUnwind {
		c = append(c, kv("panic", "unwind"))
	} else {
		c = append(c, kv("panic", "abort"))
	}
	if opts.procMacro {
		c = append(c, name("proc_macro"))
	}
	if opts.test {
		c = append(c, name("test"))
	}
	return c
}

// formatCfg renders an atom the way `rustc --print cfg` does.
func formatCfg(c session.Cfg) string {
	if !c.HasValue {
		return c.Name
	}
	return c.Name + "=" + quoteCfgValue(c.Value)
}

func quoteCfgValue(v string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range v {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		case '\r':
			b.WriteString(`\r`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// sortedCfgLines renders atoms sorted as rustc prints them.
func sortedCfgLines(atoms []session.Cfg) []string {
	seen := make(map[string]bool, len(atoms))
	out := make([]string, 0, len(atoms))
	for _, a := range atoms {
		s := formatCfg(a)
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}
