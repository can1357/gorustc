package mangle

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// rustcSym is one line of testdata/rustc_symbols.txt.
type rustcSym struct {
	sym, demangled, alternate string
}

func loadRustcSymbols(t testing.TB) (map[string]rustcSym, []string) {
	data, err := os.ReadFile("testdata/rustc_symbols.txt")
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]rustcSym{}
	var order []string
	for _, l := range strings.Split(strings.TrimRight(string(data), "\n"), "\n") {
		f := strings.Split(l, "\t")
		if len(f) != 3 {
			t.Fatalf("bad line %q", l)
		}
		m[f[0]] = rustcSym{f[0], f[1], f[2]}
		order = append(order, f[0])
	}
	return m, order
}

func readCases(t testing.TB) string {
	data, err := os.ReadFile("testdata/cases.txt")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func crateNames(src string) []string {
	var names []string
	for _, l := range strings.Split(src, "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == "crate" {
			names = append(names, f[1])
		}
	}
	return names
}

// decodeBase62 decodes rustc's base-62 digits.
func decodeBase62(s string) uint64 {
	var v uint64
	for i := range len(s) {
		v = v*62 + uint64(strings.IndexByte(base62Digits, s[i]))
	}
	return v
}

// stableIDsFromSymbols recovers the StableID rustc used for each crate from
// the fixed-length disambiguators of its crate roots in the symbols.
func stableIDsFromSymbols(syms []string, crates []string) map[string]uint64 {
	ids := map[string]uint64{}
	for _, c := range crates {
		re := regexp.MustCompile(`Cs([0-9a-zA-Z]{11})_` + strconv.Itoa(len(c)) + c)
		for _, s := range syms {
			if m := re.FindStringSubmatch(s); m != nil {
				ids[c] = decodeBase62(m[1]) + 2
				break
			}
		}
	}
	return ids
}

func newCaseHarness(t testing.TB, ids map[string]uint64) *harness {
	h := newHarness()
	if err := h.parse(readCases(t), ids); err != nil {
		t.Fatal(err)
	}
	middle.SymbolNameQuery.ProvideFor(h.tcx, symbolNameProvider)
	middle.TypeIdHashQuery.ProvideFor(h.tcx, TypeIdHash)
	return h
}

// mangleCase returns the symbol of case c as instantiated by crate (rustc's
// symbol for the test's local crate, the symbol_name query's for
// WholeProgramCrate), turning an ICE into an error.
func mangleCase(h *harness, c instCase, crate base.CrateNum) (sym string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("%v", r)
		}
	}()
	tcx := h.tcx.Fork()
	if crate == WholeProgramCrate {
		return tcx.SymbolName(c.inst), nil
	}
	return SymbolNameForInstanceInCrate(tcx, c.inst, crate), nil
}

// instantiatingSuffixRE matches an instantiating-crate component: a
// backreference or the test crate's root.
var instantiatingSuffixRE = regexp.MustCompile(`^(B[0-9a-zA-Z]*_|Cs[0-9a-zA-Z]{11}_[0-9]+[a-z_]+)$`)

// checkWholeProgram checks that the whole-program symbol wp is rustc's
// symbol for the local crate without its instantiating-crate component.
func checkWholeProgram(t *testing.T, what, wp, rustc string) {
	t.Helper()
	if wp == rustc {
		return
	}
	if !strings.HasPrefix(rustc, wp) || !instantiatingSuffixRE.MatchString(rustc[len(wp):]) {
		t.Errorf("%s: whole-program symbol %s is not rustc's %s without its instantiating crate", what, wp, rustc)
	}
}

// codegenSymbols are symbols of the object that rustc's backend creates
// on its own (EH personality reference, LLVM-introduced libcalls).
var codegenSymbols = map[string]bool{"_Unwind_Resume": true, "memcpy": true, "memset": true, "rust_eh_personality": true}

// TestDifferential mangles every instance of testdata/cases.txt and checks
// that the result is byte-for-byte a symbol rustc emitted for
// testdata/mangle_test.rs, and that every symbol rustc emitted is produced
// by some instance. The crates' StableIDs are recovered from rustc's
// symbols, so no normalization of crate disambiguators is needed.
func TestDifferential(t *testing.T) {
	rs, order := loadRustcSymbols(t)
	src := readCases(t)
	h := newCaseHarness(t, stableIDsFromSymbols(order, crateNames(src)))
	produced := map[string]int{}
	stripped := 0
	wpSeen := map[string]int{}
	for _, c := range h.insts {
		sym, err := mangleCase(h, c, h.local)
		if err != nil {
			t.Errorf("line %d: %s: %v", c.line, c.src, err)
			continue
		}
		wp, err := mangleCase(h, c, WholeProgramCrate)
		if err != nil {
			t.Errorf("line %d: %s: %v", c.line, c.src, err)
			continue
		}
		checkWholeProgram(t, fmt.Sprintf("line %d", c.line), wp, sym)
		if prev, dup := wpSeen[wp]; dup {
			t.Errorf("line %d: %s: same whole-program symbol as line %d", c.line, c.src, prev)
		}
		wpSeen[wp] = c.line
		if wp != sym {
			stripped++
		}
		if _, ok := rs[sym]; !ok {
			t.Errorf("line %d: %s:\n\tgot  %s\n\t     (not a rustc symbol)", c.line, c.src, sym)
			continue
		}
		if prev, dup := produced[sym]; dup {
			t.Errorf("line %d: %s: same symbol as line %d", c.line, c.src, prev)
		}
		produced[sym] = c.line
	}
	for _, s := range order {
		if _, ok := produced[s]; !ok && !codegenSymbols[s] {
			t.Errorf("rustc symbol not produced: %s\t%s", s, rs[s].alternate)
		}
	}
	if len(produced) < 200 {
		t.Errorf("only %d distinct symbols", len(produced))
	}
	t.Logf("%d instances, %d distinct symbols, %d rustc symbols, %d with an instantiating crate", len(h.insts), len(produced), len(order), stripped)
}

// demanglerPath builds the rustc-demangle helper (testdata/demangle.rs)
// with the oracle toolchain, or returns "" when it is not installed.
func demanglerPath(t *testing.T) string {
	tc := os.Getenv("TC")
	if tc == "" {
		home, _ := os.UserHomeDir()
		tc = filepath.Join(home, ".rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu")
	}
	rustc := filepath.Join(tc, "bin/rustc")
	lib := filepath.Join(tc, "lib/rustlib/src/rust/library/vendor/rustc-demangle-0.1.28/src/lib.rs")
	if _, err := os.Stat(rustc); err != nil {
		return ""
	}
	if _, err := os.Stat(lib); err != nil {
		return ""
	}
	dir := t.TempDir()
	rlib := filepath.Join(dir, "librustc_demangle.rlib")
	bin := filepath.Join(dir, "demangle")
	for _, args := range [][]string{
		{"--edition", "2015", "--crate-type", "rlib", "--crate-name", "rustc_demangle", "-O", "--cap-lints", "allow", lib, "-o", rlib},
		{"--edition", "2021", "-O", "testdata/demangle.rs", "--extern", "rustc_demangle=" + rlib, "-o", bin},
	} {
		if out, err := exec.Command(rustc, args...).CombinedOutput(); err != nil {
			t.Fatalf("building the demangler: %v\n%s", err, out)
		}
	}
	return bin
}

func demangleAll(t *testing.T, bin string, syms []string) map[string]rustcSym {
	cmd := exec.Command(bin)
	cmd.Stdin = strings.NewReader(strings.Join(syms, "\n") + "\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	m := map[string]rustcSym{}
	sc := bufio.NewScanner(strings.NewReader(string(out)))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		f := strings.Split(sc.Text(), "\t")
		m[f[0]] = rustcSym{f[0], f[1], f[2]}
	}
	return m
}

var crateHashRE = regexp.MustCompile(`\[[0-9a-f]+\]`)

// TestDemangle mangles every instance in whole-program mode with crate
// StableIDs different from rustc's and checks with rustc-demangle that
// each symbol demangles, in both the plain and the alternate form, to the
// text rustc's symbol for the same instance demangles to (crate hashes in
// brackets aside): dropping the instantiating crate does not change
// demangled names, so backtraces print as with rustc.
func TestDemangle(t *testing.T) {
	bin := demanglerPath(t)
	if bin == "" {
		t.Skip("oracle toolchain not installed")
	}
	rs, order := loadRustcSymbols(t)
	src := readCases(t)
	real := newCaseHarness(t, stableIDsFromSymbols(order, crateNames(src)))
	own := map[string]uint64{}
	for i, c := range crateNames(src) {
		own[c] = 0x9e3779b97f4a7c15 * uint64(i+3)
	}
	h := newCaseHarness(t, own)
	var ours []string
	pairs := map[string]string{}
	for i, c := range h.insts {
		sym, err := mangleCase(h, c, WholeProgramCrate)
		if err != nil {
			t.Fatalf("line %d: %v", c.line, err)
		}
		ref, err := mangleCase(real, real.insts[i], real.local)
		if err != nil {
			t.Fatalf("line %d: %v", c.line, err)
		}
		ours = append(ours, sym)
		pairs[sym] = ref
	}
	dm := demangleAll(t, bin, ours)
	checked := 0
	for _, sym := range ours {
		ref, ok := rs[pairs[sym]]
		if !ok {
			t.Errorf("%s: rustc-mode symbol %s is not a rustc symbol", sym, pairs[sym])
			continue
		}
		got := dm[sym]
		if crateHashRE.ReplaceAllString(got.demangled, "[]") != crateHashRE.ReplaceAllString(ref.demangled, "[]") || got.alternate != ref.alternate {
			t.Errorf("%s demangles to\n\t%s\n\t%s\nrustc's %s to\n\t%s\n\t%s", sym, got.demangled, got.alternate, ref.sym, ref.demangled, ref.alternate)
		}
		checked++
	}
	t.Logf("%d symbols demangled", checked)
}

// TestInternalSymbol checks the `__rustc` pseudo-crate disambiguator
// against the one real rustc derives from its version.
func TestInternalSymbol(t *testing.T) {
	for _, c := range []struct{ name, want string }{
		{"__rust_alloc", "_RNvCsiRsakq2HcEg_7___rustc12___rust_alloc"},
		{"rust_begin_unwind", "_RNvCsiRsakq2HcEg_7___rustc17rust_begin_unwind"},
		{"rust_eh_personality", "rust_eh_personality"},
	} {
		if got := MangleInternalSymbol(c.name); got != c.want {
			t.Errorf("MangleInternalSymbol(%q) = %q, want %q", c.name, got, c.want)
		}
	}
	if EhPersonalitySymbol() != "rust_eh_personality" {
		t.Errorf("EhPersonalitySymbol() = %q", EhPersonalitySymbol())
	}
}

func TestPunycode(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"grüße", "gre_6ka8l"},
		{"東京", "1lqs71d"},
		{"日本", "wgv71a"},
		{"Ünï", "n_jfa2d"},
		{"bücher", "bcher_kva"},
	} {
		if got := punycodeEncode(c.in); got != c.want {
			t.Errorf("punycodeEncode(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestEncodings(t *testing.T) {
	for _, c := range []struct {
		x    uint64
		want string
	}{{0, "_"}, {1, "0_"}, {62, "Z_"}, {63, "10_"}, {1 << 63, "aZl8N0y58M7_"}} {
		if got := string(appendInteger62(nil, c.x)); got != c.want {
			t.Errorf("integer62(%d) = %q, want %q", c.x, got, c.want)
		}
	}
	for _, c := range []struct {
		h    uint64
		want string
	}{{0, ""}, {1, "s_"}, {2, "s00000000000_"}, {^uint64(0), "slYGhA16ahyd_"}} {
		if got := string(appendDisambiguatorFixedLen(nil, c.h)); got != c.want {
			t.Errorf("fixed(%d) = %q, want %q", c.h, got, c.want)
		}
	}
	for _, c := range []struct{ in, want string }{
		{"foo", "3foo"}, {"_x", "2__x"}, {"", "0"}, {"0a", "2_0a"},
	} {
		if got := string(appendIdent(nil, c.in)); got != c.want {
			t.Errorf("ident(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if got := string(appendHex128(nil, base.Uint128{Hi: 1, Lo: 2})); got != "10000000000000002" {
		t.Errorf("hex128 = %q", got)
	}
	if got := ProcMacroDeclsSymbol(0xab); got != "__rustc_proc_macro_decls_000000ab__" {
		t.Errorf("ProcMacroDeclsSymbol = %q", got)
	}
}

// TestConstPlaceholders checks the const forms that only appear in
// identity-instantiated impl headers: parameters print as `p`, unevaluated
// constants as the path of their definition with its args.
func TestConstPlaceholders(t *testing.T) {
	_, order := loadRustcSymbols(t)
	src := readCases(t)
	h := newCaseHarness(t, stableIDsFromSymbols(order, crateNames(src)))
	const crate = "CsfsA1fip5ts2_11mangle_test"
	cu := h.defs["mangle_test::cu"]
	for _, c := range []struct {
		t    *ty.Ty
		want string
	}{
		{ty.NewArray(ty.Types.U8, ty.NewParamConst(0, "N")), "Ahp"},
		{ty.NewArray(ty.Types.U8, ty.NewUnevaluatedConst(ty.UnevaluatedConst{Def: h.defs["mangle_test::ST"]})), "AhNvC" + crate[1:] + "2ST"},
		{ty.NewArray(ty.Types.U8, ty.NewUnevaluatedConst(ty.UnevaluatedConst{Def: cu, Args: ty.NewArgs(ty.ConstArg(ty.NewUsizeConst(3)))})), "AhINvC" + crate[1:] + "2cuKj3_E"},
		{ty.NewTup(ty.NewParam(0, "T"), ty.NewParam(1, "U")), "TppE"},
	} {
		m := newMangler(h.tcx, "", false)
		m.printType(c.t)
		if got := m.finish(); got != c.want {
			t.Errorf("%v: got %s, want %s", c.t, got, c.want)
		}
	}
}

// TestShimSuffixes checks the shim kinds the oracle crate cannot produce:
// KCFI reify reasons, thread-local and future-drop shims, the by-move
// coroutine-closure shim and async drop glue.
func TestShimSuffixes(t *testing.T) {
	_, order := loadRustcSymbols(t)
	src := readCases(t)
	h := newCaseHarness(t, stableIDsFromSymbols(order, crateNames(src)))
	tcx := h.tcx
	tc := h.defs["mangle_test::tc"]
	st := h.defs["mangle_test::ST"]
	clo := h.defs["mangle_test::roots_coroutines::{closure#2}"]
	cor := h.defs["mangle_test::af::{closure#0}"]
	gcor := h.defs["mangle_test::ag::{closure#0}"]
	closureArgs := ty.NewArgsFromTys(ty.Types.Unit, ty.Types.Unit, ty.Types.Unit, ty.Types.Unit)
	corTy := ty.NewCoroutine(cor, ty.NewArgsFromTys(ty.Types.Unit, ty.Types.Unit, ty.Types.Unit, ty.Types.Unit, ty.Types.Unit))
	gcorTy := ty.NewCoroutine(gcor, ty.NewArgsFromTys(ty.Types.U8, ty.Types.Unit, ty.Types.Unit, ty.Types.Unit, ty.Types.Unit, ty.Types.Unit))
	const crate = "CsfsA1fip5ts2_11mangle_test"
	for _, c := range []struct {
		inst ty.Instance
		want string
	}{
		{ty.Instance{Def: ty.InstanceKind{Tag: ty.InstReifyShim, Def: tc, Reify: ty.ReifyFnPtr}}, "_RNSNvC" + crate[1:] + "2tc11reify_fnptrB3_"},
		{ty.Instance{Def: ty.InstanceKind{Tag: ty.InstReifyShim, Def: tc, Reify: ty.ReifyVtable}}, "_RNSNvC" + crate[1:] + "2tc12reify_vtableB3_"},
		{ty.Instance{Def: ty.InstanceKind{Tag: ty.InstThreadLocalShim, Def: st}}, "_RNSNvC" + crate[1:] + "2ST3tls"},
		{ty.Instance{Def: ty.InstanceKind{Tag: ty.InstConstructCoroutineInClosureShim, Def: clo, Flag: true}, Args: closureArgs}, "_RNSNCNvC" + crate[1:] + "16roots_coroutiness0_07by_moveB5_"},
		{ty.Instance{Def: ty.InstanceKind{Tag: ty.InstFutureDropPollShim, Def: cor, Ty: corTy}, Args: corTy.Args()}, "_RNSNCNvC" + crate[1:] + "2af04dropB5_"},
		// Async drop glue prints the coroutine's def with only the dropped
		// type (the coroutine's first argument) as argument; for
		// async_drop_in_place's coroutine that is its parent's argument.
		{ty.Instance{Def: ty.InstanceKind{Tag: ty.InstAsyncDropGlue, Def: gcor, Ty: gcorTy}, Args: gcorTy.Args()}, "_RNCINvC" + crate[1:] + "2aghE0B4_"},
	} {
		if got := SymbolNameForInstanceInCrate(tcx, c.inst, h.local); got != c.want {
			t.Errorf("%v:\n\tgot  %s\n\twant %s", c.inst.Def.Tag, got, c.want)
		}
		checkWholeProgram(t, fmt.Sprint(c.inst.Def.Tag), tcx.SymbolName(c.inst), c.want)
	}
	if got, want := MangleCgu(tcx, h.local, 3), "_RNSC"+crate[1:]+"s1_3cgu"; got != want {
		t.Errorf("MangleCgu = %s, want %s", got, want)
	}
	if got, want := MangleCguNamed(tcx, h.local, "ab"), "_RINSC"+crate[1:]+"3cguKRe6162_E"; got != want {
		t.Errorf("MangleCguNamed = %s, want %s", got, want)
	}
	if got, want := TypeIdForTraitRef(tcx, h.defs["mangle_test::Tr"]), "NtC"+crate[1:]+"2Tr"; got != want {
		t.Errorf("TypeIdForTraitRef = %s, want %s", got, want)
	}
}
