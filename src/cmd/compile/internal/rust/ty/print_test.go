package ty

import (
	"os"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
)

func u8c(v uint64) *Const  { return NewIntConst(Types.U8, base.U128From64(v)) }
func u32c(v uint64) *Const { return NewIntConst(Types.U32, base.U128From64(v)) }

func strConst(s string) *Const {
	var cs []*Const
	for i := range len(s) {
		cs = append(cs, u8c(uint64(s[i])))
	}
	return NewValueConst(Types.StaticStr, BranchValTree(cs...))
}

func T(t *Ty) GenericArg          { return TypeArg(t) }
func C(c *Const) GenericArg       { return ConstArg(c) }
func fnPtr(in []*Ty, out *Ty) *Ty { return NewFnPtr(NewFnSig(in, out, false, Safe, AbiRust)) }

// typeNameWorld builds, in a mock definition table, the types printed by
// testdata/type_name.rs, in the same order as testdata/type_name.golden
// (the output of that program compiled by the real rustc).
func typeNameWorld(t *testing.T) (*mockEnv, []*Ty) {
	e := newMockEnv()
	e.crate("core")
	e.crate("alloc")
	e.crate("std")
	tn := e.crate("tn")

	debug := e.trait("core::fmt::Debug")
	send := e.trait("core::marker::Send")
	sync := e.trait("core::marker::Sync")
	e.autos[send], e.autos[sync] = true, true
	any := e.trait("core::any::Any")
	fnOnce := e.trait("core::ops::function::FnOnce", tp("Args"))
	fnOnceOutput := e.assocTy(fnOnce, "Output")
	fnMut := e.trait("core::ops::function::FnMut", tp("Args"))
	fnT := e.trait("core::ops::function::Fn", tp("Args"))
	e.fnTraits[fnT], e.fnTraits[fnMut], e.fnTraits[fnOnce] = ClosureFn, ClosureFnMut, ClosureFnOnce
	iterator := e.trait("core::iter::traits::iterator::Iterator")
	item := e.assocTy(iterator, "Item")
	future := e.trait("core::future::future::Future")
	futOutput := e.assocTy(future, "Output")
	clone := e.trait("core::clone::Clone")
	cloneFn := e.child(clone, DPValueNs, "clone")
	e.setGenerics(cloneFn, clone, false)

	global := e.adt("alloc::alloc::Global", AdtStruct)
	globalTy := e.ty(global)
	vec := e.adt("alloc::vec::Vec", AdtStruct, tp("T"), tpd("A", globalTy))
	option := e.adt("core::option::Option", AdtEnum, tp("T"))
	e.variant(option, "None", base.CtorConst, true)
	some := e.variant(option, "Some", base.CtorFn, true, "0")
	result := e.adt("core::result::Result", AdtEnum, tp("T"), tp("E"))
	str := e.adt("alloc::string::String", AdtStruct)
	randomState := e.adt("std::hash::random::RandomState", AdtStruct)
	hashMap := e.adt("std::collections::hash::map::HashMap", AdtStruct, tp("K"), tp("V"), tpd("S", e.ty(randomState)))
	box := e.adt("alloc::boxed::Box", AdtStruct, tp("T"), tpd("A", globalTy))
	rc := e.adt("alloc::rcs::rc::Rc", AdtStruct, tp("T"), tpd("A", globalTy))
	refCell := e.adt("core::cell::RefCell", AdtStruct, tp("T"))
	pin := e.adt("core::pin::Pin", AdtStruct, tp("Ptr"))
	nonZero := e.adt("core::num::nonzero::NonZero", AdtStruct, tp("T"))
	nonNull := e.adt("core::ptr::non_null::NonNull", AdtStruct, tp("T"))
	phantom := e.adt("core::marker::PhantomData", AdtStruct, tp("T"))
	drop := e.path("core::mem::drop", DPValueNs)
	e.setGenerics(drop, base.NoDef, false, tp("T"))

	wrapper := e.adt("tn::Wrapper", AdtStruct, tp("T"), tpd("U", Types.U16))
	arr := e.adt("tn::Arr", AdtStruct, cp("N"))
	ch := e.adt("tn::Ch", AdtStruct, cp("C"))
	bb := e.adt("tn::B", AdtStruct, cp("X"))
	ii := e.adt("tn::I", AdtStruct, cp("X"))
	ss := e.adt("tn::S", AdtStruct, cp("X"))
	pp := e.adt("tn::P", AdtStruct)
	e.adtDef(pp).Variants[0].Fields = []FieldDef{{Name: "a"}, {Name: "b"}}
	wp := e.adt("tn::WP", AdtStruct, cp("X"))
	ee := e.adt("tn::E", AdtEnum)
	e.variant(ee, "A", base.CtorConst, true)
	e.variant(ee, "B", base.CtorFn, true, "0")
	e.variant(ee, "C", 0, false, "x")
	we := e.adt("tn::WE", AdtStruct, cp("X"))
	tr := e.trait("tn::Tr", tp("T"))
	trOut := e.assocTy(tr, "Out")
	sup := e.trait("tn::Sup")
	self := Types.SelfParam
	e.md(sup).superPreds = []SpannedPredicate{
		{Pred: NewTraitRef(iterator, T(self)).ToPredicate()},
		{Pred: NewProjectionPredicate(ProjectionPredicate{
			Alias: AliasTerm{Kind: ProjectionTy, Def: item, Args: NewArgs(T(self))},
			Term:  TypeTerm(Types.U8)})},
	}
	st := e.adt("tn::St", AdtStruct)
	stTy := e.ty(st)
	t2 := e.trait("tn::T2")
	t2g := e.child(t2, DPValueNs, "g")
	e.setGenerics(t2g, t2, false)

	implSt := e.child(tn, DPImpl, "")
	e.md(implSt).typeOf = stTy
	stF := e.child(implSt, DPValueNs, "f")
	e.setGenerics(stF, implSt, false)
	inner := e.adtIn(stF, "Inner", AdtStruct)
	implT2 := e.child(tn, DPImpl, "")
	e.md(implT2).typeOf = stTy
	e.md(implT2).implTrait = &TraitRef{Def: t2, Args: NewArgs(T(stTy))}
	implG := e.child(implT2, DPValueNs, "g")
	e.setGenerics(implG, implT2, false)
	inner2 := e.adtIn(implG, "Inner2", AdtStruct)
	m := e.path("tn::m", DPTypeNs)
	h := e.child(m, DPValueNs, "h")
	deep := e.adtIn(h, "Deep", AdtStruct, tp("T"))
	implM := e.child(m, DPImpl, "")
	e.md(implM).typeOf = stTy
	k := e.child(implM, DPValueNs, "k")
	e.setGenerics(k, implM, false)
	i3 := e.adtIn(k, "I3", AdtStruct)
	foo := e.path("tn::foo", DPValueNs)
	gener := e.path("tn::gener", DPValueNs)
	e.setGenerics(gener, base.NoDef, false, tp("T"))
	implVec := e.child(e.path("alloc::vec", DPTypeNs), DPImpl, "")
	e.setGenerics(implVec, base.NoDef, false, tp("T"))
	e.md(implVec).typeOf = e.ty(vec, T(NewParam(0, "T")), T(globalTy))
	vecNew := e.child(implVec, DPValueNs, "new")
	e.setGenerics(vecNew, implVec, false)
	mainFn := e.path("tn::main", DPValueNs)
	closure := e.child(mainFn, DPClosure, "")
	e.setGenerics(closure, mainFn, false,
		pspec{name: "<closure_kind>", synthetic: true}, pspec{name: "<closure_signature>", synthetic: true},
		pspec{name: "<upvars>", synthetic: true})
	local := e.adtIn(mainFn, "Local", AdtStruct)
	someCtor := e.adtDef(option).Variants[1].CtorDef
	_ = some

	vecOf := func(t *Ty) *Ty { return e.ty(vec, T(t), T(globalTy)) }
	boxOf := func(t *Ty) *Ty { return e.ty(box, T(t), T(globalTy)) }
	exTr := func(d base.DefId, args ...GenericArg) ExistentialPredicate {
		return ExTraitPred(ExistentialTraitRef{Def: d, Args: NewArgs(args...)})
	}
	exProj := func(d base.DefId, term *Ty, args ...GenericArg) ExistentialPredicate {
		return ExProjectionPred(ExistentialProjection{Def: d, Args: NewArgs(args...), Term: TypeTerm(term)})
	}
	dyn := func(ps ...ExistentialPredicate) *Ty { return NewDynamic(NewExistentialPredicates(ps...)) }
	fnDyn := func(trait base.DefId, ins []*Ty, out *Ty, extra ...ExistentialPredicate) *Ty {
		tup := NewTup(ins...)
		return dyn(append([]ExistentialPredicate{exTr(trait, T(tup)), exProj(fnOnceOutput, out, T(tup))}, extra...)...)
	}
	vt := func(t *Ty, v ValTree) *Const { return NewValueConst(t, v) }
	pTy, eTy := e.ty(pp), e.ty(ee)

	tys := []*Ty{
		Types.Bool, Types.Char, Types.I8, Types.I16, Types.I32, Types.I64, Types.I128, Types.Isize,
		Types.U8, Types.U16, Types.U32, Types.U64, Types.U128, Types.Usize, Types.F32, Types.F64, Types.Str,
		Types.Unit, NewTup(Types.I32), NewTup(Types.I32, Types.U8), Types.Never,
		Types.StaticStr, NewMutRef(NewSlice(Types.U8)), NewArrayUsize(Types.U8, 3),
		NewArrayUsize(NewArrayUsize(Types.U16, 2), 0), NewImmPtr(Types.U8), NewMutPtr(dyn(exTr(debug))),
		vecOf(Types.I32),
		e.ty(option, T(Types.StaticStr)),
		e.ty(result, T(vecOf(Types.U8)), T(e.ty(str))),
		e.ty(hashMap, T(e.ty(str)), T(vecOf(Types.U8)), T(e.ty(randomState))),
		boxOf(fnDyn(fnT, []*Ty{Types.I32}, Types.I32)),
		boxOf(fnDyn(fnMut, nil, Types.Unit)),
		boxOf(fnDyn(fnOnce, []*Ty{Types.U8, Types.U16}, Types.Unit, ExAutoTraitPred(send))),
		dyn(exTr(iterator), exProj(item, Types.U8)),
		dyn(exTr(debug), ExAutoTraitPred(send), ExAutoTraitPred(sync)),
		dyn(ExAutoTraitPred(sync), ExAutoTraitPred(send)),
		dyn(exTr(any), ExAutoTraitPred(sync), ExAutoTraitPred(send)),
		dyn(exTr(tr, T(Types.U8)), exProj(trOut, Types.I32, T(Types.U8))),
		dyn(exTr(sup), exProj(item, Types.U8)),
		dyn(exTr(sup), exProj(item, Types.U8), ExAutoTraitPred(send)),
		fnPtr(nil, Types.Unit), fnPtr([]*Ty{Types.U8}, Types.U8),
		NewFnPtr(NewFnSig([]*Ty{Types.I32}, Types.I32, true, Unsafe, AbiC)),
		NewFnPtr(NewFnSig(nil, Types.Unit, false, Safe, AbiC)),
		NewFnPtr(NewFnSig(nil, Types.Never, false, Unsafe, AbiRust)),
		NewFnPtr(NewFnSig([]*Ty{Types.U8}, Types.Unit, false, Safe, AbiSystem)),
		fnPtr([]*Ty{NewImmRef(Types.U8)}, NewImmRef(Types.U8)),
		fnPtr([]*Ty{Types.StaticStr}, Types.Unit),
		NewImmRef(fnDyn(fnT, []*Ty{NewImmRef(Types.U8)}, Types.Unit)),
		e.ty(wrapper, T(Types.U8), T(Types.U16)),
		e.ty(wrapper, T(Types.U8), T(Types.U32)),
		e.ty(wrapper, T(e.ty(wrapper, T(Types.I8), T(Types.U16))), T(Types.U16)),
		e.ty(arr, C(NewUsizeConst(3))),
		e.ty(arr, C(NewUsizeConst(^uint64(0)))),
		e.ty(ch, C(vt(Types.Char, LeafValTree(ScalarIntFromChar('a'))))),
		e.ty(ch, C(vt(Types.Char, LeafValTree(ScalarIntFromChar('\n'))))),
		e.ty(ch, C(vt(Types.Char, LeafValTree(ScalarIntFromChar('\''))))),
		e.ty(bb, C(NewBoolConst(true))),
		e.ty(ii, C(NewIntConst(Types.I8, base.U128FromI64(-5)))),
		e.ty(ii, C(NewIntConst(Types.I8, base.U128FromI64(-128)))),
		e.ty(ii, C(NewIntConst(Types.I8, base.U128FromI64(127)))),
		e.ty(ss, C(strConst(`hi"x`))),
		e.ty(wp, C(vt(pTy, BranchValTree(u8c(1), NewBoolConst(true))))),
		e.ty(we, C(vt(eTy, BranchValTree(u32c(0))))),
		e.ty(we, C(vt(eTy, BranchValTree(u32c(1), u8c(3))))),
		e.ty(we, C(vt(eTy, BranchValTree(u32c(2), u8c(4))))),
		e.ty(rc, T(e.ty(refCell, T(vecOf(Types.U8)))), T(globalTy)),
		e.ty(pin, T(boxOf(dyn(exTr(future), exProj(futOutput, Types.Unit), ExAutoTraitPred(send))))),
		NewPat(Types.U32, NewRangePattern(u32c(1), u32c(0xffffffff))),
		NewPat(Types.I8, NewRangePattern(NewIntConst(Types.I8, base.U128FromI64(-3)), NewIntConst(Types.I8, base.U128FromI64(4)))),
		e.ty(nonZero, T(Types.U32)),
		e.ty(option, T(e.ty(nonNull, T(Types.U8)))),
		e.ty(phantom, T(fnPtr(nil, Types.U8))),
		NewImmRef(NewMutRef(NewImmRef(Types.U8))),
		boxOf(Types.U8Slice), boxOf(Types.Str),
		NewArrayUsize(Types.StaticStr, 2),
		NewTup(fnPtr(nil, Types.Unit), NewArrayUsize(Types.U8, 1)),
		e.ty(inner), e.ty(inner2), e.ty(deep, T(Types.U8)), e.ty(i3),
		NewFnDef(foo, GenericArgs{}),
		NewFnDef(gener, NewArgs(T(Types.U8))),
		NewFnDef(drop, NewArgs(T(vecOf(Types.U8)))),
		NewFnDef(vecNew, NewArgs(T(Types.U8))),
		NewFnDef(cloneFn, NewArgs(T(Types.U8))),
		NewFnDef(t2g, NewArgs(T(stTy))),
		NewFnDef(stF, GenericArgs{}),
		NewClosure(closure, NewClosureArgs(GenericArgs{}, Types.I8, fnPtr([]*Ty{Types.U8}, Types.U8), Types.Unit).Args),
		e.ty(local),
		NewFnDef(someCtor, NewArgs(T(Types.U8))),
	}
	return e, tys
}

// regionDeviations are golden lines (1-based) where gorustc deliberately
// differs: types with late-bound regions print `&` instead of `&'_ ` because
// regions are erased.
var regionDeviations = map[int]string{
	48: "fn(&u8) -> &u8",
	49: "fn(&str)",
	50: "&dyn core::ops::function::Fn(&u8)",
}

func TestTypeNameMatchesRustc(t *testing.T) {
	golden, err := os.ReadFile("testdata/type_name.golden")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Split(strings.TrimRight(string(golden), "\n"), "\n")
	e, tys := typeNameWorld(t)
	if len(tys) != len(want) {
		t.Fatalf("built %d types, golden has %d lines", len(tys), len(want))
	}
	for i, ty := range tys {
		w := want[i]
		if d, ok := regionDeviations[i+1]; ok {
			w = d
		}
		if got := TypeName(e, ty); got != w {
			t.Errorf("line %d: TypeName = %q, want %q", i+1, got, w)
		}
	}
}

func TestDisplayPrinting(t *testing.T) {
	e, tys := typeNameWorld(t)
	_ = tys
	foo, _ := e.lookup(e.crate("tn"), "foo")
	e.md(foo).fnSig = NewFnSig([]*Ty{Types.U8}, Types.Unit, false, Safe, AbiRust)
	gener, _ := e.lookup(e.crate("tn"), "gener")
	e.md(gener).fnSig = NewFnSig([]*Ty{NewParam(0, "T")}, Types.Unit, false, Safe, AbiRust)
	cases := []struct {
		ty   *Ty
		want string
	}{
		{NewFnDef(foo, GenericArgs{}), "fn(u8) {tn::foo}"},
		{NewFnDef(gener, NewArgs(T(Types.U16))), "fn(u16) {tn::gener::<u16>}"},
		{NewParam(1, "T"), "T"},
		{NewTyVar(3), "_"},
		{NewIntVar(0), "{integer}"},
		{NewFloatVar(0), "{float}"},
		{Types.Error, "{type error}"},
		{NewArray(Types.U8, NewParamConst(0, "N")), "[u8; N]"},
		{NewTup(NewParam(0, "T")), "(T,)"},
	}
	for _, c := range cases {
		if got := Print(e, c.ty); got != c.want {
			t.Errorf("Print = %q, want %q", got, c.want)
		}
	}
	// Type names print parameters and inference variables as `_`.
	if got := TypeName(e, NewTup(NewParam(0, "T"), NewTyVar(1))); got != "(_, _)" {
		t.Errorf("TypeName params = %q", got)
	}
}

func TestPrintInstancesAndPredicates(t *testing.T) {
	e, _ := typeNameWorld(t)
	tn := e.crate("tn")
	gener, _ := e.lookup(tn, "gener")
	clone, _ := e.lookup(e.path("core::clone", DPTypeNs), "Clone")
	cloneFn, _ := e.lookup(clone, "clone")
	inst := NewInstance(gener, NewArgs(T(Types.U8)))
	if got := PrintInstance(e, inst); got != "tn::gener::<u8>" {
		t.Errorf("instance = %q", got)
	}
	vec := e.path("alloc::vec::Vec", DPTypeNs)
	global := e.path("alloc::alloc::Global", DPTypeNs)
	vecU8 := e.ty(vec, T(Types.U8), T(e.ty(global)))
	if got := PrintInstance(e, NewInstance(gener, NewArgs(T(vecU8)))); got != "tn::gener::<alloc::vec::Vec<u8>>" {
		t.Errorf("nested value path = %q", got)
	}
	implVec, _ := e.lookup(e.path("alloc::vec", DPTypeNs), "")
	vecNew, _ := e.lookup(implVec, "new")
	if got := PrintInstance(e, NewInstance(vecNew, NewArgs(T(Types.U8)))); got != "alloc::vec::Vec::<u8>::new" {
		t.Errorf("inherent method value path = %q", got)
	}
	shim := Instance{Def: InstanceKind{Tag: InstCloneShim, Def: cloneFn, Ty: NewTup(Types.U8, Types.U8)}, Args: NewArgs(T(NewTup(Types.U8, Types.U8)))}
	if got := PrintInstance(e, shim); got != "<(u8, u8) as core::clone::Clone>::clone - shim((u8, u8))" {
		t.Errorf("shim = %q", got)
	}
	virt := Instance{Def: InstanceKind{Tag: InstVirtual, Def: cloneFn, Index: 3}, Args: NewArgs(T(Types.U8))}
	if got := PrintInstance(e, virt); got != "<u8 as core::clone::Clone>::clone - virtual#3" {
		t.Errorf("virtual = %q", got)
	}
	tp := NewTraitRef(clone, T(Types.U8)).ToPredicate()
	if got := PrintPredicate(e, tp); got != "u8: core::clone::Clone" {
		t.Errorf("trait predicate = %q", got)
	}
	iterator := e.path("core::iter::traits::iterator::Iterator", DPTypeNs)
	item, _ := e.lookup(iterator, "Item")
	pp := NewProjectionPredicate(ProjectionPredicate{Alias: AliasTerm{Kind: ProjectionTy, Def: item, Args: NewArgs(T(NewParam(0, "I")))}, Term: TypeTerm(Types.U8)})
	if got := PrintPredicate(e, pp); got != "<I as core::iter::traits::iterator::Iterator>::Item == u8" {
		t.Errorf("projection predicate = %q", got)
	}
	if got := PrintTraitRef(e, NewTraitRef(clone, T(Types.U8))); got != "<u8 as core::clone::Clone>" {
		t.Errorf("trait ref = %q", got)
	}
	// Without an environment, definitions print as DefIds.
	if got := NewTup(Types.U8, Types.Unit).String(); got != "(u8, ())" {
		t.Errorf("String = %q", got)
	}
}
