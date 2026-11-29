package tyutil

import (
	"os"
	"strings"
	"testing"

	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

func readTestdata(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestNeedsDropAgainstRustc compares NeedsDrop with std::mem::needs_drop
// as evaluated by the real rustc (testdata/needs_drop.out).
func TestNeedsDropAgainstRustc(t *testing.T) {
	w := newWorld(t, crateSrc{"app", readTestdata(t, "needs_drop.rs")})
	lines := strings.Split(strings.TrimSpace(readTestdata(t, "needs_drop.out")), "\n")
	if len(lines) < 60 {
		t.Fatalf("only %d cases", len(lines))
	}
	for _, l := range lines {
		i := strings.LastIndexByte(l, ' ')
		src, want := l[:i], l[i+1:] == "true"
		got := w.tcx.NeedsDrop(ty.FullyMonomorphized, w.ty(src))
		if got != want {
			t.Errorf("needs_drop::<%s>() = %v, rustc says %v", src, got, want)
		}
	}
}

func TestNeedsDropGeneric(t *testing.T) {
	w := newWorld(t, crateSrc{"app", `
struct Gen<T> { t: T }
fn f<T, U: Copy>(t: T, u: U) {}
`})
	tcx := w.tcx
	env := ty.TypingEnv{Mode: ty.PostAnalysis, ParamEnv: tcx.ParamEnv(w.def("f"))}
	g := tcx.GenericsOf(w.def("f"))
	tp := ty.NewParam(g.OwnParams[0].Index, "T")
	up := ty.NewParam(g.OwnParams[1].Index, "U")
	gen := func(a *ty.Ty) *ty.Ty { return ty.NewAdt(tcx.AdtDef(w.def("Gen")), ty.NewArgsFromTys(a)) }
	for _, c := range []struct {
		t    *ty.Ty
		want bool
	}{
		{tp, true},
		{up, false},
		{gen(tp), true},
		{gen(up), false},
		{ty.NewTup(up, ty.Types.U8), false},
		{ty.NewArrayUsize(tp, 0), false},
		{ty.NewArrayUsize(tp, 2), true},
	} {
		if got := tcx.NeedsDrop(env, c.t); got != c.want {
			t.Errorf("NeedsDrop(%v) = %v, want %v", c.t, got, c.want)
		}
	}
	// adt_drop_tys of a generic struct is its parameter.
	tys, always := tcx.AdtDropTys(w.def("Gen"))
	if always || len(tys) != 1 || tys[0].Kind() != ty.Param {
		t.Errorf("AdtDropTys(Gen) = %v, %v", tys, always)
	}
	_ = middle.NumCommonVtableEntries
}

func TestHasSignificantDrop(t *testing.T) {
	w := newWorld(t, crateSrc{"app", `
struct HasDrop;
impl Drop for HasDrop { fn drop(&mut self) {} }
#[rustc_insignificant_dtor]
struct Quiet { v: Vec<u8> }
impl Drop for Quiet { fn drop(&mut self) {} }
struct Wrap<T> { t: T }
`})
	for _, c := range []struct {
		src  string
		want bool
	}{
		{"u8", false},
		{"String", false},
		{"Vec<u8>", false},
		{"Vec<HasDrop>", true},
		{"Box<u8>", false},
		{"Box<HasDrop>", true},
		{"HasDrop", true},
		{"Quiet", false},
		{"Wrap<Quiet>", false},
		{"Wrap<HasDrop>", true},
		{"(u8, HasDrop)", true},
		{"[HasDrop; 0]", false},
		{"Option<Vec<HasDrop>>", true},
	} {
		if got := w.tcx.HasSignificantDrop(ty.FullyMonomorphized, w.ty(c.src)); got != c.want {
			t.Errorf("HasSignificantDrop(%s) = %v, want %v", c.src, got, c.want)
		}
	}
}

func TestAdtDestructor(t *testing.T) {
	w := newWorld(t, crateSrc{"app", `
struct HasDrop;
impl Drop for HasDrop { fn drop(&mut self) {} }
struct NoDrop;
`})
	d := w.tcx.AdtDestructor(w.def("HasDrop"))
	if d == nil || w.tcx.ItemName(d.Did) != "drop" {
		t.Errorf("AdtDestructor(HasDrop) = %v", d)
	}
	if d := w.tcx.AdtDestructor(w.def("NoDrop")); d != nil {
		t.Errorf("AdtDestructor(NoDrop) = %v", d)
	}
}

// TestNeedsDropFastPath checks that the allocation-free summary used by
// NeedsDrop agrees with the materialized drop components, and that the
// trivial cases do not allocate.
func TestNeedsDropFastPath(t *testing.T) {
	w := newWorld(t, crateSrc{"app", readTestdata(t, "needs_drop.rs")})
	lines := strings.Split(strings.TrimSpace(readTestdata(t, "needs_drop.out")), "\n")
	for _, l := range lines {
		src := l[:strings.LastIndexByte(l, ' ')]
		typ := w.ty(src)
		for _, async := range []bool{false, true} {
			comps, always := middle.NeedsDropComponentsWithAsync(typ, async)
			first, n, alw := middle.DropComponentsSummary(typ, async)
			if alw != always || !always && (n != len(comps) || n > 0 && first != comps[0]) {
				t.Errorf("%s (async %v): summary (%v, %d, %v), components (%v, %v)", src, async, first, n, alw, comps, always)
			}
		}
	}
	env := ty.FullyMonomorphized
	for _, src := range []string{"(u8, u32)", "[(u8, &String); 4]", "Option<u8>", "(String, u8)"} {
		typ := w.ty(src)
		w.tcx.NeedsDrop(env, typ) // warm the query caches
		if a := testing.AllocsPerRun(100, func() { w.tcx.NeedsDrop(env, typ) }); a != 0 {
			t.Errorf("NeedsDrop(%s) allocates %v objects per call", src, a)
		}
	}
}
