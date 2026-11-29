package tyutil

import (
	"strings"
	"testing"

	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// TestInhabitedAgainstRustc compares IsInhabitedFrom with the empty-match
// exhaustiveness checks of the real rustc (testdata/inhabited.out).
func TestInhabitedAgainstRustc(t *testing.T) {
	w := newWorld(t, crateSrc{"app", readTestdata(t, "inhabited.rs")})
	tcx := w.tcx
	lines := strings.Split(strings.TrimSpace(readTestdata(t, "inhabited.out")), "\n")
	for _, l := range lines {
		name, want, _ := strings.Cut(l, " ")
		fn := w.def(name)
		param := tcx.FnSig(fn).Input(0)
		got := tcx.IsInhabitedFrom(param, w.info[fn].module, ty.FullyMonomorphized)
		if got != (want == "inhabited") {
			t.Errorf("%s: IsInhabitedFrom(%v) = %v, rustc says %s", name, w.tyStr(param), got, want)
		}
	}
}

func TestInhabitedPredicates(t *testing.T) {
	w := newWorld(t,
		crateSrc{"lib", `
#[non_exhaustive]
pub enum NE {}
pub enum Void {}
mod m { pub struct Priv { v: super::Void } }
`},
		crateSrc{"app", `
struct Gen<T> { pub t: T }
struct Holder { ne: NE }
`})
	tcx := w.tcx
	env := ty.FullyMonomorphized
	libRoot, appRoot := middle.CrateRoot(w.def("NE").Krate), middle.CrateRoot(w.def("Holder").Krate)
	ne := w.ty("NE")
	if tcx.IsInhabitedFrom(ne, libRoot, env) {
		t.Error("non_exhaustive enum must be uninhabited in its own crate")
	}
	if !tcx.IsInhabitedFrom(ne, appRoot, env) || !tcx.IsInhabitedFrom(w.ty("Holder"), appRoot, env) {
		t.Error("non_exhaustive enum of another crate must be inhabited")
	}
	if tcx.IsPrivatelyUninhabited(ne, env, appRoot.Krate) || !tcx.IsPrivatelyUninhabited(ne, env, libRoot.Krate) {
		t.Error("IsPrivatelyUninhabited of non_exhaustive enum")
	}
	priv := w.ty("Priv")
	if !tcx.IsInhabitedFrom(priv, libRoot, env) || !tcx.IsPrivatelyUninhabited(priv, env, libRoot.Krate) {
		t.Error("privately uninhabited struct")
	}
	// Generic predicate instantiated later.
	p := tcx.InhabitedPredicateForDef(w.def("Gen"))
	if p.Kind != middle.InhabGenericType {
		t.Errorf("Gen<T> predicate kind %d", p.Kind)
	}
	if p.Instantiate(tcx, ty.NewArgsFromTys(w.ty("Void"))).Kind != middle.InhabFalse {
		t.Error("Gen<Void> should be uninhabited")
	}
	if p.Instantiate(tcx, ty.NewArgsFromTys(ty.Types.U8)).Kind != middle.InhabTrue {
		t.Error("Gen<u8> should be inhabited")
	}
	// Opsem inhabitedness ignores visibility.
	for _, c := range []struct {
		src  string
		want bool
	}{
		{"Void", false}, {"Priv", false}, {"&Void", false}, {"*const Void", true}, {"[Void; 0]", true},
		{"Option<Void>", true}, {"Gen<(u8, Void)>", false}, {"Holder", false}, {"Result<u8, Void>", true},
	} {
		if got := tcx.IsOpsemInhabited(w.ty(c.src), env); got != c.want {
			t.Errorf("IsOpsemInhabited(%s) = %v, want %v", c.src, got, c.want)
		}
	}
}
