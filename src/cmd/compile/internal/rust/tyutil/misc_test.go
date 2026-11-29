package tyutil

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

const miscSrc = `
trait D { fn d(&self); }
trait Tr2 {}
struct S;
impl Tr2 for S {}
impl StructuralPartialEq for S {}
struct NoPeq;
struct Tail<T: ?Sized> { a: u8, t: T }
struct Fixed { a: u8 }
struct SliceTail { a: u8, s: [u8] }
struct Bounded<T> { t: T }
struct Nest<T: ?Sized> { x: Tail<T> }
struct Un<T: ?Sized, V> { v: V, t: Box<T> }
struct Un2<T> { a: T, b: T }
enum E1 { A, B }
fn f<T>() where T: Tr2 {}
trait Tr {}
impl Tr for str {}
impl Tr for Tail<[u8]> {}
impl Tr for u8 {}
impl<T: ?Sized> Tr for Nest<T> {}
`

func TestSizedness(t *testing.T) {
	w := newWorld(t, crateSrc{"app", miscSrc})
	tcx := w.tcx
	tail := w.def("Tail")
	tparam := tcx.TypeOf(tail).Args().TypeAt(0)
	for _, c := range []struct {
		adt  string
		kind middle.SizedTraitKind
		want *ty.Ty
	}{
		{"Tail", middle.SizedTrait, tparam},
		{"Tail", middle.MetaSizedTrait, tparam},
		{"Fixed", middle.SizedTrait, nil},
		{"SliceTail", middle.SizedTrait, ty.Types.U8Slice},
		{"SliceTail", middle.MetaSizedTrait, nil},
		{"Bounded", middle.SizedTrait, nil},
		{"Nest", middle.SizedTrait, tcx.TypeOf(w.def("Nest")).Args().TypeAt(0)},
		{"E1", middle.SizedTrait, nil},
		{"Option", middle.MetaSizedTrait, nil},
		{"MaybeUninit", middle.SizedTrait, nil},
	} {
		if got := tcx.AdtSizednessConstraint(w.def(c.adt), c.kind); got != c.want {
			t.Errorf("AdtSizednessConstraint(%s, %d) = %v, want %v", c.adt, c.kind, got, c.want)
		}
	}
	if p := tcx.UnsizingParamsForAdt(w.def("Un")); len(p) != 2 || !p[0] || p[1] {
		t.Errorf("UnsizingParamsForAdt(Un) = %v", p)
	}
	if p := tcx.UnsizingParamsForAdt(w.def("Un2")); len(p) != 1 || p[0] {
		t.Errorf("UnsizingParamsForAdt(Un2) = %v", p)
	}
	want := map[string]bool{"str": true, "Tail<[u8]>": true, "u8": false}
	for _, i := range tcx.AllImpls(w.def("Tr")) {
		self := tcx.ImplTraitHeader(i).TraitRef.SelfTy()
		w2, ok := want[w.tyStr(self)]
		if !ok {
			w2 = false // Nest<T>
		}
		if got := tcx.ImplSelfIsGuaranteedUnsized(i); got != w2 {
			t.Errorf("ImplSelfIsGuaranteedUnsized(%v) = %v", self, got)
		}
	}
}

func TestTailsAndMetadata(t *testing.T) {
	w := newWorld(t, crateSrc{"app", miscSrc})
	tcx := w.tcx
	env := ty.FullyMonomorphized
	if got := tcx.StructTailForCodegen(w.ty("Tail<Tail<[u8]>>"), env); got != ty.Types.U8Slice {
		t.Errorf("struct tail = %v", got)
	}
	a, b := tcx.StructLockstepTailsForCodegen(w.ty("Tail<Tail<u8>>"), w.ty("Tail<Tail<dyn D>>"), env)
	if a != ty.Types.U8 || b != w.ty("dyn D") {
		t.Errorf("lockstep tails = %v, %v", a, b)
	}
	a, b = tcx.StructLockstepTailsForCodegen(w.ty("Tail<u8>"), w.ty("Nest<u8>"), env)
	if a != w.ty("Tail<u8>") || b != w.ty("Nest<u8>") {
		t.Errorf("lockstep tails of different structs = %v, %v", a, b)
	}
	id := func(t *ty.Ty) *ty.Ty { return t }
	dm := ty.NewAdt(tcx.AdtDef(w.req("dyn_metadata")), ty.NewArgsFromTys(w.ty("dyn D")))
	for _, c := range []struct {
		src  string
		want *ty.Ty
	}{
		{"[u8]", ty.Types.Usize}, {"str", ty.Types.Usize}, {"Tail<[u8]>", ty.Types.Usize},
		{"Tail<dyn D>", dm}, {"u8", ty.Types.Unit}, {"(u8, [u16])", ty.Types.Usize}, {"Fixed", ty.Types.Unit},
	} {
		if got := tcx.PtrMetadataTy(w.ty(c.src), id); got != c.want {
			t.Errorf("PtrMetadataTy(%s) = %v, want %v", c.src, got, c.want)
		}
	}
	if m, ok := tcx.PtrMetadataTyOrTail(tcx.TypeOf(w.def("Tail")), id); ok || m.Kind() != ty.Param {
		t.Errorf("PtrMetadataTyOrTail(Tail<T>) = %v, %v", m, ok)
	}
	if !tcx.TypeHasMetadata(w.ty("Tail<[u8]>"), env) || tcx.TypeHasMetadata(w.ty("Fixed"), env) {
		t.Error("TypeHasMetadata")
	}
	if d := tcx.DiscriminantTy(w.ty("E1")); d != ty.Types.Isize {
		t.Errorf("DiscriminantTy(E1) = %v", d)
	}
	if d := tcx.DiscriminantTy(w.ty("Fixed")); d != ty.Types.U8 {
		t.Errorf("DiscriminantTy(Fixed) = %v", d)
	}
	if d := tcx.DiscriminantTy(tcx.TypeOf(w.def("Tail")).Args().TypeAt(0)); d.Kind() != ty.Alias {
		t.Errorf("DiscriminantTy(T) = %v", d)
	}
	if !tcx.IsStructuralEqShallow(w.ty("S")) || tcx.IsStructuralEqShallow(w.ty("NoPeq")) ||
		!tcx.IsStructuralEqShallow(w.ty("(u8, NoPeq)")) || tcx.IsStructuralEqShallow(ty.Types.F64) {
		t.Error("IsStructuralEqShallow")
	}
}

func TestImpossibleClauses(t *testing.T) {
	w := newWorld(t, crateSrc{"app", miscSrc})
	tcx := w.tcx
	f := w.def("f")
	if !tcx.InstantiateAndCheckImpossibleClauses(f, ty.NewArgsFromTys(ty.Types.U8)) {
		t.Error("u8: Tr2 should be impossible")
	}
	if tcx.InstantiateAndCheckImpossibleClauses(f, ty.NewArgsFromTys(w.ty("S"))) {
		t.Error("S: Tr2 holds")
	}
	tr2 := w.def("Tr2")
	if !tcx.ImpossibleClauses(ty.NewClauses(ty.NewTraitRef(tr2, ty.TypeArg(ty.Types.U8)).ToPredicate())) ||
		tcx.ImpossibleClauses(ty.NewClauses(ty.NewTraitRef(tr2, ty.TypeArg(w.ty("S"))).ToPredicate())) {
		t.Error("ImpossibleClauses")
	}
	// Clauses with parameters are skipped.
	if tcx.InstantiateAndCheckImpossibleClauses(f, tcx.IdentityArgs(f)) {
		t.Error("generic clauses are not impossible")
	}
}

func TestNumericAndAliases(t *testing.T) {
	for _, c := range []struct {
		t        *ty.Ty
		min, max base.Uint128
	}{
		{ty.Types.I8, base.U128From64(0x80), base.U128From64(0x7f)},
		{ty.Types.U16, base.Uint128{}, base.U128From64(0xffff)},
		{ty.Types.I64, base.U128From64(1 << 63), base.U128From64(1<<63 - 1)},
		{ty.Types.U128, base.Uint128{}, base.Uint128{}.Not()},
		{ty.Types.Char, base.Uint128{}, base.U128From64(0x10FFFF)},
		{ty.Types.F32, base.U128From64(0xFF800000), base.U128From64(0x7F800000)},
	} {
		min, max, ok := middle.NumericMinAndMaxAsBits(c.t)
		if !ok || min != c.min || max != c.max {
			t.Errorf("NumericMinAndMaxAsBits(%v) = %v %v %v", c.t, min, max, ok)
		}
	}
	if _, _, ok := middle.NumericMinAndMaxAsBits(ty.Types.Bool); ok {
		t.Error("bool is not numeric")
	}

	w := newWorld(t, crateSrc{"app", miscSrc})
	tcx := w.tcx
	// type Al<T> = Vec<T>; as a lazy (free) alias.
	al := w.create(middle.CrateRoot(w.def("S").Krate), base.DefTyAlias, ty.DPTypeNs, "Al", middle.DefData{})
	pdef := w.create(al, base.DefTyParam, ty.DPTypeNs, "T", middle.DefData{})
	w.info[al].generics = ty.NewGenerics(base.NoDef, 0, []ty.GenericParamDef{{Name: "T", Def: pdef}}, false)
	w.info[al].typeOf = ty.NewAdt(tcx.AdtDef(w.def("Vec")), ty.NewArgsFromTys(ty.NewParam(0, "T")))
	free := ty.NewAlias(ty.AliasTy{Kind: ty.Free, Def: al, Args: ty.NewArgsFromTys(ty.Types.U8)})
	if got := tcx.PeelOffFreeAliasTys(free); got != w.ty("Vec<u8>") {
		t.Errorf("PeelOffFreeAliasTys = %v", got)
	}
	if got := middle.ExpandFreeAliasTys(tcx, ty.NewTup(free, ty.NewImmRef(free))); got != w.ty("(Vec<u8>, &Vec<u8>)") {
		t.Errorf("ExpandFreeAliasTys = %v", got)
	}
}

func TestImpossibleAssociatedItemAndAsyncDrop(t *testing.T) {
	w := newWorld(t, crateSrc{"app", `
trait Q { fn f(&self) where Self: Copy {} fn g(&self) {} }
struct NotCopy;
#[derive(Clone, Copy)]
struct IsCopy;
impl Q for NotCopy {}
impl Q for IsCopy {}
struct AD;
impl AsyncDrop for AD { async fn drop(self: Pin<&mut Self>) {} }
`})
	tcx := w.tcx
	q := w.def("Q")
	f, g := w.item(q, "f"), w.item(q, "g")
	nc, ic := w.implNamed("Q", "NotCopy"), w.implNamed("Q", "IsCopy")
	if !tcx.IsImpossibleAssociatedItem(nc, f) || tcx.IsImpossibleAssociatedItem(nc, g) || tcx.IsImpossibleAssociatedItem(ic, f) {
		t.Error("IsImpossibleAssociatedItem")
	}
	env := ty.FullyMonomorphized
	if !tcx.NeedsAsyncDrop(env, w.ty("AD")) || !tcx.NeedsAsyncDrop(env, w.ty("Box<AD>")) || tcx.NeedsAsyncDrop(env, ty.Types.U8) {
		t.Error("NeedsAsyncDrop")
	}
	if d := tcx.AdtAsyncDestructor(w.def("AD")); d == nil || tcx.AdtAsyncDestructor(w.def("NotCopy")) != nil {
		t.Errorf("AdtAsyncDestructor = %v", d)
	}
}

// TestConcurrentQueries runs the providers from many goroutines on one
// compilation (run with -race).
func TestConcurrentQueries(t *testing.T) {
	w := newWorld(t, crateSrc{"app", readTestdata(t, "vtables.rs")})
	trs := w.dumpedVtables()
	done := make(chan []int, 8)
	for range 8 {
		tcx := w.tcx.Fork()
		go func() {
			var lens []int
			for _, tr := range trs {
				lens = append(lens, len(tcx.VtableEntries(tr)))
				tcx.IsDynCompatible(tr.Def)
				tcx.NeedsDrop(ty.FullyMonomorphized, tr.SelfTy())
				tcx.ImplParent(tcx.AllImpls(tr.Def)[0])
			}
			done <- lens
		}()
	}
	first := <-done
	for range 7 {
		if got := <-done; len(got) != len(first) {
			t.Fatal("nondeterministic results")
		} else {
			for i := range got {
				if got[i] != first[i] {
					t.Fatal("nondeterministic vtable sizes")
				}
			}
		}
	}
}
