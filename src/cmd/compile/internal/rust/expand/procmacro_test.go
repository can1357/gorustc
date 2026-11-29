package expand

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/procmacro"
)

var (
	pmOnce sync.Once
	pmDir  string
	pmLib  string
	pmPool *procmacro.Pool
	pmErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if pmPool != nil {
		pmPool.Close()
	}
	if pmDir != "" {
		os.RemoveAll(pmDir)
	}
	os.Exit(code)
}

// testProcMacros builds testdata/pm/pmtest.rs with the real rustc and
// loads it into a proc-macro server pool (once per test binary).
func testProcMacros(t testing.TB) (string, *procmacro.Library) {
	t.Helper()
	rustc := filepath.Join(toolchain(), "bin/rustc")
	srv := filepath.Join(toolchain(), "libexec/rust-analyzer-proc-macro-srv")
	for _, p := range []string{rustc, srv} {
		if _, err := os.Stat(p); err != nil {
			t.Skipf("toolchain not installed: %v", err)
		}
	}
	var lib *procmacro.Library
	pmOnce.Do(func() {
		pmDir, pmErr = os.MkdirTemp("", "expand-pm")
		if pmErr != nil {
			return
		}
		pmLib = filepath.Join(pmDir, "libpmtest.so")
		src, _ := filepath.Abs("testdata/pm/pmtest.rs")
		out, err := exec.Command(rustc, "--crate-type", "proc-macro", "--crate-name", "pmtest", "--edition", "2021", "-o", pmLib, src).CombinedOutput()
		if err != nil {
			pmErr = fmt.Errorf("rustc: %v\n%s", err, out)
			return
		}
		pmPool = procmacro.NewPool(srv, 2)
	})
	if pmErr != nil {
		t.Fatal(pmErr)
	}
	lib, err := pmPool.Load(pmLib)
	if err != nil {
		t.Fatal(err)
	}
	return pmLib, lib
}

// registerProcMacros makes the fake resolver resolve the test macros.
func registerProcMacros(lib *procmacro.Library) func(*fakeResolver) {
	return func(r *fakeResolver) {
		for _, m := range lib.Macros() {
			var helpers []string
			if m.Name == "ShowInput" {
				helpers = []string{"helper"}
			}
			ext, err := NewSyntaxExtension(ProcMacroExtKind(&ProcMacro{Lib: lib, Name: m.Name, Kind: m.Kind}),
				base.Span{}, helpers, base.Edition2021, m.Name, nil)
			if err != nil {
				r.t.Fatal(err)
			}
			r.procs[m.Name] = ext
		}
	}
}

const pmPrelude = "extern crate pmtest;\nuse pmtest::{ShowInput, record, replace, respan_attr, make, remember, recall};\n"

var pmCases = []struct{ name, src string }{
	{"derive_cfg_fields", "#[derive(ShowInput)]\nstruct S<#[cfg(windows)] W, T> {\n    #[cfg(windows)] w: W,\n    /// doc\n    #[helper] #[cfg_attr(unix, helper)] u: T,\n    #[cfg_attr(windows, helper)] v: u8,\n}"},
	{"derive_enum_cfg", "#[derive(ShowInput)]\nenum E { #[cfg(windows)] A, B(#[cfg(unix)] u8, #[cfg(windows)] u16), C { #[cfg(not(unix))] x: u8, y: u8 } }"},
	{"derive_in_fn", "fn f() {\n    #[derive(ShowInput)]\n    struct L { #[cfg(windows)] a: u8, b: u8 }\n}"},
	{"derive_order_with_attr", "#[cfg_attr(unix, record(R5))]\n#[derive(ShowInput)]\n#[helper]\nstruct T { x: u8 }"},
	{"attr_on_fn", "#[record(R1)]\nfn f() -> u8 { 1 + 2 }"},
	{"attr_on_impl_item", "struct S;\nimpl S {\n    #[record(R2)]\n    fn g() {}\n}"},
	{"attr_on_stmt_item", "fn f() {\n    #[record(R3)]\n    fn inner() {}\n}"},
	{"attr_on_stmt", "#![feature(proc_macro_hygiene, stmt_expr_attributes)]\nfn f() {\n    #[replace]\n    let x = 1;\n}"},
	{"attr_replace_item", "#[replace]\nstruct Gone;"},
	{"bang_positions", "make!(fn made() {});\nfn f(v: Option<u8>) -> u8 {\n    let a: make!(u8) = make!(1 + 2);\n    match v { make!(Some(1)) => a, _ => 0 }\n}"},
	{"out_of_order_attr_tokens", "#[respan_attr]\nstruct Q {\n    a: u8,\n}"},
	{"bang_stmt", "fn f() {\n    make!(let z = 3;);\n    make! { let y = 4; }\n}"},
}

func TestProcMacros(t *testing.T) {
	libPath, lib := testProcMacros(t)
	for _, c := range pmCases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			src := c.src
			prefix := ""
			if len(src) > 2 && src[:2] == "#!" {
				i := 0
				for i < len(src) && src[i] != '\n' {
					i++
				}
				prefix, src = src[:i+1], src[i+1:]
			}
			writeTree(t, dir, map[string]string{"lib.rs": prefix + pmPrelude + src + "\n"})
			root := filepath.Join(dir, "lib.rs")
			golden := filepath.Join("testdata/pm", c.name+".expanded")
			if *update {
				out := rustcExpanded(t, root, "2021", "--extern", "pmtest="+libPath)
				if err := os.WriteFile(golden, []byte(out), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Skip("no golden (run with -update)")
			}
			res, sm, _, err := expandFile(t, testCrate{root: root, edition: base.Edition2021, setup: registerProcMacros(lib)})
			if err != nil {
				t.Fatalf("expand: %v", err)
			}
			checkNodeIds(t, res.Crate)
			got := printExpanded(res, sm, root)
			if got != string(want) {
				t.Errorf("mismatch with rustc: %s\n--- got:\n%s", diffLines(string(want), got), got)
			}
		})
	}
}

// TestProcMacroSessionState checks that a crate's proc-macro expansions
// run in one process in rustc's order: `recall!()` sees every `#[remember]`
// expanded before it (fixpoint order: attribute invocations collected
// earlier in the crate expand first).
func TestProcMacroSessionState(t *testing.T) {
	_, lib := testProcMacros(t)
	src := pmPrelude + "#[remember]\nstruct A;\n#[remember]\nstruct B;\nconst SEEN: &str = recall!();\n"
	for i := range 2 {
		sess := pmPool.NewSession()
		dir := t.TempDir()
		writeTree(t, dir, map[string]string{"lib.rs": src})
		root := filepath.Join(dir, "lib.rs")
		res, sm, r, err := expandFile(t, testCrate{root: root, edition: base.Edition2021, setup: registerProcMacros(lib), pmSession: sess})
		sess.Close()
		if err != nil {
			t.Fatalf("expand: %v", err)
		}
		_ = r
		got := printExpanded(res, sm, root)
		if !strings.Contains(got, `const SEEN: &str = "A,B";`) {
			t.Fatalf("run %d: state not kept per crate session:\n%s", i, got)
		}
	}
}
