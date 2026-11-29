package expand

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
)

// upstreamSrc is crate `a`: exported macros covering `$crate`,
// `local_inner_macros`, nested upstream invocations, builtins inside an
// upstream body, hygienic locals and a decl macro.
const upstreamSrc = `#![feature(decl_macro)]
pub fn helper() -> u32 { 1 }
#[macro_export]
macro_rules! call_helper { () => { $crate::helper() } }
#[macro_export]
macro_rules! twice { ($e:expr) => { ($e, $e) } }
#[macro_export(local_inner_macros)]
macro_rules! outer { ($e:expr) => { twice!($e) } }
#[macro_export]
macro_rules! make_fn { ($n:ident) => { pub fn $n() -> &'static str { concat!(stringify!($n), "!") } } }
#[macro_export]
macro_rules! hyg { ($e:expr) => {{ let x = 10; x + $e }} }
pub macro dm($e:expr) { $e * 2 }
`

// downstreamSrc is crate `b`, invoking a's macros.
const downstreamSrc = `#![feature(decl_macro)]
#[macro_use]
extern crate a;
use a::dm;
make_fn!(hello);
pub fn f() -> (u32, (u8, u8), (u8, u8), i32, i32) {
    let x = 1;
    (call_helper!(), twice!(1), outer!(2), hyg!(x), dm!(3))
}
`

// TestUpstreamMacroFromMetadata expands a downstream crate whose upstream
// macros are available only as middle.MacroDefData whose bodies went
// through the syntax token codec (as they will through crate metadata),
// and compares the result with rustc expanding against the real
// upstream rlib.
func TestUpstreamMacroFromMetadata(t *testing.T) {
	rustc := filepath.Join(toolchain(), "bin/rustc")
	if _, err := os.Stat(rustc); err != nil {
		t.Skipf("toolchain not installed: %v", err)
	}
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"a.rs": upstreamSrc, "b.rs": downstreamSrc})
	golden := filepath.Join("testdata/crosscrate", "b.expanded")
	if *update {
		cmd := exec.Command(rustc, "--edition", "2021", "--crate-type", "lib", "--crate-name", "a", "-o", "liba.rlib", "a.rs")
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("rustc a: %v\n%s", err, out)
		}
		out := rustcExpandedIn(t, dir, "b.rs", "2021", "--crate-name", "b", "--extern", "a=liba.rlib")
		os.MkdirAll("testdata/crosscrate", 0o755)
		if err := os.WriteFile(golden, []byte(out), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Skip("no golden (run with -update)")
	}

	// Upstream: expand crate 1 and turn its macro definitions into
	// records.
	sm := base.NewSourceMap()
	resA, _, _, err := expandFile(t, testCrate{root: filepath.Join(dir, "a.rs"), edition: base.Edition2021, name: "a", num: 1, sm: sm})
	if err != nil {
		t.Fatalf("expand a: %v", err)
	}
	ids := &syntax.AttrIdGenerator{}
	upstream := map[string]upstreamMacro{}
	var idx base.DefIndex
	for _, it := range resA.Crate.Items {
		md, ok := it.Kind.(*syntax.ItemMacroDef)
		if !ok {
			continue
		}
		ext, _, err := CompileDeclarativeMacro(&md.Def, md.Ident, it.Attrs, it.Span, base.Edition2021)
		if err != nil {
			t.Fatal(err)
		}
		data := MacroDefDataOf(ext, md.Ident.Name, syntax.ContainsAttrName(it.Attrs, "macro_export"))
		// The body crosses the crate boundary as bytes.
		w := &codec.Writer{}
		syntax.EncodeTokens(w, data.Body, syntax.RawSpanHooks{})
		decoded := *data
		decoded.Body = syntax.DecodeTokens(codec.NewReader(w.Bytes()), syntax.RawSpanHooks{Ids: ids})
		if !decoded.Body.EqUnspanned(data.Body) {
			t.Fatalf("macro %s: body changed through the codec", md.Ident.Name)
		}
		idx++
		upstream[md.Ident.Name] = upstreamMacro{def: base.DefId{Krate: 1, Index: idx}, data: &decoded}
	}
	if len(upstream) != 6 {
		t.Fatalf("found %d upstream macros, want 6", len(upstream))
	}

	// Downstream: crate 0 sees a's macros only through the records.
	cache := NewMacroCache(nil)
	res, _, _, err := expandFile(t, testCrate{root: filepath.Join(dir, "b.rs"), edition: base.Edition2021, name: "b", sm: sm,
		setup: func(r *fakeResolver) { r.upstream, r.cache = upstream, cache }})
	if err != nil {
		t.Fatalf("expand b: %v", err)
	}
	checkNodeIds(t, res.Crate)
	got := printExpanded(res, sm, filepath.Join(dir, "b.rs"))
	if got != string(want) {
		t.Errorf("mismatch with rustc: %s\n--- got:\n%s", diffLines(string(want), got), got)
	}
	// One compiled extension per DefId for the whole session.
	for name, u := range upstream {
		e1, _ := cache.Extension(u.def, u.data)
		e2, _ := cache.Extension(u.def, u.data)
		if e1 != e2 {
			t.Errorf("macro %s compiled twice", name)
		}
	}
	if k := upstream["dm"].data.Kind; k != middle.MacroDefDecl {
		t.Errorf("dm kind %d, want MacroDefDecl", k)
	}
}
