package mono

import (
	"slices"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// binEnv creates a bin compilation of crates app (root) and core with a
// `core::lang_start::<T>` lang item and `main` as entry function.
func binEnv(t *testing.T, extra ...string) (*env, base.DefId, config) {
	e := newEnv(t, session.CrateBin, append([]string{"app", "core"}, extra...)...)
	start, _ := e.fn(1, "lang_start", "T")
	e.lang.Set(middle.LangItemStart, start)
	e.body(start).ret()
	main, _ := e.fn(0, "main")
	dropGlueLang(e)
	cfg := config{entryFn: func(*middle.Ctxt) (base.DefId, bool) { return main, true }}
	return e, main, cfg
}

var entryItems = []string{"fn main", "fn core::lang_start::<()>"}

func want(items ...string) []string { return append(slices.Clone(entryItems), items...) }

func TestDirectGenericRecursiveCalls(t *testing.T) {
	e, main, cfg := binEnv(t)
	foo, fooT := e.fn(0, "foo", "T")
	bar, barU := e.fn(0, "bar", "U")
	unused, _ := e.fn(0, "unused")
	e.body(unused).ret()
	// main calls foo::<i32> and foo::<u8>; foo::<T> calls bar::<T>, which
	// calls foo::<T> again (recursion through the visited set).
	e.body(main).call(fnOp(foo, ty.Types.I32)).call(fnOp(foo, ty.Types.U8)).ret()
	e.body(foo).call(fnOp(bar, fooT[0])).ret()
	e.body(bar).call(fnOp(foo, barU[0])).ret()

	c := e.collect(cfg)
	e.noErrors(c)
	e.wantItems(c, want("fn foo::<i32>", "fn foo::<u8>", "fn bar::<i32>", "fn bar::<u8>")...)
	users := c.Usage.UserItems(mir.MonoFnItem(ty.NewInstance(foo, ty.NewArgsFromTys(ty.Types.I32))))
	var names []string
	for _, u := range users {
		names = append(names, e.tcx.MonoItemString(u))
	}
	slices.Sort(names)
	if got := strings.Join(names, ","); got != "fn bar::<i32>,fn main" {
		t.Errorf("users of foo::<i32> = %s", got)
	}
}

func TestTraitStaticDispatch(t *testing.T) {
	e, main, cfg := binEnv(t)
	s := ty.NewAdt(e.strct(0, "S"), ty.GenericArgs{})
	tr, trM := e.trait(0, "Tr", "m")
	_, implM := e.impl(0, tr, s, "m")
	e.resolve[resolveKey{trM[0], ty.NewArgsFromTys(s)}] = ty.NewInstance(implM[0], ty.GenericArgs{})
	e.body(implM[0]).ret()
	e.body(main).call(fnOp(trM[0], s)).ret()
	c := e.collect(cfg)
	e.noErrors(c)
	e.wantItems(c, want("fn <S as Tr>::m")...)
}

// closure defines a closure of kind k inside parent taking no arguments.
func (e *env) closure(parent base.DefId, k ty.ClosureKind) (base.DefId, *ty.Ty) {
	d := e.tcx.CreateDef(parent, ty.DefPathData{Kind: ty.DPClosure}, middle.DefData{Kind: base.DefClosure})
	sig := ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{ty.NewTup()}, ty.Types.Unit, false, ty.Safe, ty.AbiRustCall))
	args := ty.NewClosureArgs(ty.GenericArgs{}, ty.FromClosureKind(k), sig, ty.NewTup()).Args
	e.body(d, ty.NewTup()).ret()
	return d, ty.NewClosure(d, args)
}

func TestClosures(t *testing.T) {
	e, main, cfg := binEnv(t)
	fnTrait, fnCall := e.trait(1, "Fn", "call")
	fnMut, fnMutCall := e.trait(1, "FnMut", "call_mut")
	fnOnce, fnOnceCall := e.trait(1, "FnOnce", "call_once")
	e.lang.Set(middle.LangItemFn, fnTrait)
	e.lang.Set(middle.LangItemFnMut, fnMut)
	e.lang.Set(middle.LangItemFnOnce, fnOnce)

	c1, c1Ty := e.closure(main, ty.ClosureFn)     // called through Fn::call
	c2, c2Ty := e.closure(main, ty.ClosureFnMut)  // called by value: FnOnce shim
	c3, c3Ty := e.closure(main, ty.ClosureFnOnce) // called through FnOnce::call_once
	c4, c4Ty := e.closure(main, ty.ClosureFn)     // coerced to a fn pointer
	unit := ty.NewTup()
	e.resolve[resolveKey{fnCall[0], ty.NewArgsFromTys(c1Ty, unit)}] = ty.NewInstance(c1, c1Ty.Args())
	e.resolve[resolveKey{fnOnceCall[0], ty.NewArgsFromTys(c2Ty, unit)}] = e.tcx.FnOnceAdapterInstance(c2, c2Ty.Args())
	e.resolve[resolveKey{fnMutCall[0], ty.NewArgsFromTys(c2Ty, unit)}] = ty.NewInstance(c2, c2Ty.Args())
	e.resolve[resolveKey{fnOnceCall[0], ty.NewArgsFromTys(c3Ty, unit)}] = ty.NewInstance(c3, c3Ty.Args())
	e.resolve[resolveKey{fnMutCall[0], ty.NewArgsFromTys(c4Ty, unit)}] = ty.NewInstance(c4, c4Ty.Args())

	// The FnOnce adapter shim of an FnMut closure calls call_mut on its
	// Self argument (polymorphic body instantiated with the shim args).
	shim := e.tcx.FnOnceAdapterInstance(c2, c2Ty.Args()).Def
	e.shim(shim).call(fnOp(fnMutCall[0], ty.NewParam(0, "Self"), ty.NewParam(1, "Args"))).ret()
	shim4 := e.tcx.FnOnceAdapterInstance(c4, c4Ty.Args()).Def
	e.shim(shim4).call(fnOp(fnMutCall[0], ty.NewParam(0, "Self"), ty.NewParam(1, "Args"))).ret()

	fnPtr := ty.NewFnPtr(ty.NewFnSig(nil, ty.Types.Unit, false, ty.Safe, ty.AbiRust))
	b := e.body(main).call(fnOp(fnCall[0], c1Ty, unit)).call(fnOp(fnOnceCall[0], c2Ty, unit)).call(fnOp(fnOnceCall[0], c3Ty, unit))
	l4 := b.local(c4Ty)
	b.assign(fnPtr, &mir.Cast{Kind: mir.PointerCoercionCast(ty.PointerCoercion{Kind: ty.ClosureFnPointer}, mir.CoercionImplicit), Operand: mir.MoveOf(mir.PlaceFromLocal(l4)), Ty: fnPtr}).ret()

	c := e.collect(cfg)
	e.noErrors(c)
	got := e.itemStrings(c)
	for _, inst := range []ty.Instance{
		ty.NewInstance(c1, c1Ty.Args()), ty.NewInstance(c2, c2Ty.Args()), ty.NewInstance(c3, c3Ty.Args()), ty.NewInstance(c4, c4Ty.Args()),
		e.tcx.FnOnceAdapterInstance(c2, c2Ty.Args()), e.tcx.FnOnceAdapterInstance(c4, c4Ty.Args()),
	} {
		if s := e.tcx.MonoItemString(mir.MonoFnItem(inst)); !slices.Contains(got, s) {
			t.Errorf("missing %s in\n%s", s, strings.Join(got, "\n"))
		}
	}
	if len(got) != 8 {
		t.Errorf("got %d items:\n%s", len(got), strings.Join(got, "\n"))
	}
}

func TestFnPointerReification(t *testing.T) {
	e, main, cfg := binEnv(t)
	f, _ := e.fn(0, "f")
	g, _ := e.fn(0, "g")
	e.cgAttrs[g] = &middle.CodegenFnAttrs{Flags: middle.AttrTrackCaller}
	e.body(f).ret()
	e.body(g).ret()
	fnPtr := ty.NewFnPtr(ty.NewFnSig(nil, ty.Types.Unit, false, ty.Safe, ty.AbiRust))
	reify := mir.PointerCoercionCast(ty.PointerCoercion{Kind: ty.ReifyFnPointer}, mir.CoercionImplicit)
	e.body(main).
		assign(fnPtr, &mir.Cast{Kind: reify, Operand: fnOp(f), Ty: fnPtr}).
		assign(fnPtr, &mir.Cast{Kind: reify, Operand: fnOp(g), Ty: fnPtr}).ret()
	c := e.collect(cfg)
	e.noErrors(c)
	e.wantItems(c, want("fn f", "fn g - shim(reify)")...)
}

// vtableWorld defines `trait Super { fn sm(&self); }`, `trait Sub: Super
// { fn a(&self); fn b(&self) where Self: Sized; }`, struct S implementing
// both, and returns dyn Sub.
func vtableWorld(e *env, self *ty.Ty) (dynSub *ty.Ty, sub base.DefId, items []string) {
	super, superM := e.trait(0, "Super", "sm")
	sub, subM := e.trait(0, "Sub", "a", "b")
	_, implSuper := e.impl(0, super, self, "sm")
	_, implSub := e.impl(0, sub, self, "a", "b")
	for _, m := range append(implSuper, implSub...) {
		e.body(m).ret()
	}
	_ = superM
	_ = subM
	e.vtables[ty.NewTraitRef(sub, ty.TypeArg(self))] = append(middle.CommonVtableEntries(),
		middle.VtblEntry{Kind: middle.VtblMethod, Instance: ty.NewInstance(implSuper[0], ty.GenericArgs{})},
		middle.VtblEntry{Kind: middle.VtblMethod, Instance: ty.NewInstance(implSub[0], ty.GenericArgs{})},
		middle.VtblEntry{Kind: middle.VtblVacant}, // b: where Self: Sized
	)
	dynSub = ty.NewDynamic(ty.NewExistentialPredicates(ty.ExistentialPredicate{Kind: ty.ExTrait, Def: sub}))
	return dynSub, sub, []string{"fn <" + e.tcx.TyDebugString(self) + " as Super>::sm", "fn <" + e.tcx.TyDebugString(self) + " as Sub>::a"}
}

func dropGlueLang(e *env) base.DefId {
	if dg, ok := e.lang.Get(middle.LangItemDropGlue); ok {
		return dg
	}
	dg, _ := e.fn(1, "drop_glue", "T")
	e.lang.Set(middle.LangItemDropGlue, dg)
	return dg
}

func TestVtableOnUnsizing(t *testing.T) {
	e, main, cfg := binEnv(t)
	dropGlueLang(e)
	s := ty.NewAdt(e.strct(0, "S"), ty.GenericArgs{})
	e.needsDrop[s] = true
	dynSub, _, methods := vtableWorld(e, s)
	unsize := mir.PointerCoercionCast(ty.PointerCoercion{Kind: ty.Unsize}, mir.CoercionImplicit)

	// Unsizing through a struct tail: &Wrap<S> -> &Wrap<dyn Sub>.
	wrapDef := e.strctIn(0, "Wrap", []string{"T"}, ty.Types.U8, ty.NewParam(0, "T"))
	wrapS := ty.NewAdt(wrapDef, ty.NewArgsFromTys(s))
	wrapDyn := ty.NewAdt(wrapDef, ty.NewArgsFromTys(dynSub))

	// A custom CoerceUnsized smart pointer: Rc<S> -> Rc<dyn Sub> (field 0
	// is the coerced *const T).
	coerceTrait, _ := e.trait(1, "CoerceUnsized")
	e.lang.Set(middle.LangItemCoerceUnsized, coerceTrait)
	rcDef := e.strctIn(0, "Rc", []string{"T"}, ty.NewImmPtr(ty.NewParam(0, "T")))
	rcImpl := e.free(e.tcx.CreateDef(e.roots[0], ty.DefPathData{Kind: ty.DPImpl}, middle.DefData{Kind: base.DefImpl, ImplOfTrait: true}))
	t2 := ty.NewAdt(e.strct(0, "T2"), ty.GenericArgs{})
	_, _, methods2 := vtableWorldSecond(e, t2)
	rcT2 := ty.NewAdt(rcDef, ty.NewArgsFromTys(t2))
	rcDyn := ty.NewAdt(rcDef, ty.NewArgsFromTys(dynSub))
	e.selects[ty.NewTraitRef(coerceTrait, ty.TypeArg(rcT2), ty.TypeArg(rcDyn))] = &middle.ImplSource{Kind: middle.ImplSourceUserDefined, Impl: rcImpl}
	e.coerce[rcImpl] = 0

	b := e.body(main)
	lref := b.local(ty.NewImmRef(s))
	lwrap := b.local(ty.NewImmRef(wrapS))
	lrc := b.local(rcT2)
	ldyn := b.local(ty.NewImmRef(dynSub))
	b.assign(ty.NewImmRef(dynSub), &mir.Cast{Kind: unsize, Operand: mir.CopyOf(mir.PlaceFromLocal(lref)), Ty: ty.NewImmRef(dynSub)}).
		assign(ty.NewImmRef(wrapDyn), &mir.Cast{Kind: unsize, Operand: mir.CopyOf(mir.PlaceFromLocal(lwrap)), Ty: ty.NewImmRef(wrapDyn)}).
		assign(rcDyn, &mir.Cast{Kind: unsize, Operand: mir.MoveOf(mir.PlaceFromLocal(lrc)), Ty: rcDyn}).
		// Trait object to trait object (upcasting) needs no new vtable.
		assign(ty.NewImmRef(dynSub), &mir.Cast{Kind: unsize, Operand: mir.CopyOf(mir.PlaceFromLocal(ldyn)), Ty: ty.NewImmRef(dynSub)}).
		ret()
	c := e.collect(cfg)
	e.noErrors(c)
	// S needs drop: its glue is reified into the vtable; T2 does not.
	items := want(append(methods, methods2...)...)
	items = append(items, "fn core::drop_glue::<S> - shim(Some(S))")
	e.wantItems(c, items...)
}

// vtableWorldSecond implements the vtableWorld traits for another type.
func vtableWorldSecond(e *env, self *ty.Ty) (*ty.Ty, base.DefId, []string) {
	var super, sub base.DefId
	for _, d := range e.items[0].FreeItems {
		switch n, _ := e.tcx.OptItemName(d); n {
		case "Super":
			super = d
		case "Sub":
			sub = d
		}
	}
	_, implSuper := e.impl(0, super, self, "sm")
	_, implSub := e.impl(0, sub, self, "a", "b")
	for _, m := range append(implSuper, implSub...) {
		e.body(m).ret()
	}
	e.vtables[ty.NewTraitRef(sub, ty.TypeArg(self))] = append(middle.CommonVtableEntries(),
		middle.VtblEntry{Kind: middle.VtblMethod, Instance: ty.NewInstance(implSuper[0], ty.GenericArgs{})},
		middle.VtblEntry{Kind: middle.VtblMethod, Instance: ty.NewInstance(implSub[0], ty.GenericArgs{})},
		middle.VtblEntry{Kind: middle.VtblVacant},
	)
	n := e.tcx.TyDebugString(self)
	return nil, sub, []string{"fn <" + n + " as Super>::sm", "fn <" + n + " as Sub>::a"}
}

func TestDropGlueTransitive(t *testing.T) {
	e, main, cfg := binEnv(t)
	dg := dropGlueLang(e)
	dropTrait, _ := e.trait(1, "Drop", "drop")
	e.lang.Set(middle.LangItemDrop, dropTrait)

	inner := ty.NewAdt(e.strct(0, "Inner"), ty.GenericArgs{})
	_, innerDrop := e.impl(0, dropTrait, inner, "drop")
	e.body(innerDrop[0]).ret()
	myBoxDef := e.strctIn(1, "MyBox", []string{"T"}, ty.NewImmPtr(ty.NewParam(0, "T")))
	boxU32 := ty.NewAdt(myBoxDef, ty.NewArgsFromTys(ty.Types.U32))
	dealloc, deallocT := e.fn(1, "box_free", "T")
	e.body(dealloc, ty.NewImmPtr(deallocT[0])).ret()
	outer := ty.NewAdt(e.strct(0, "Outer", inner, boxU32, ty.Types.U32), ty.GenericArgs{})
	for _, t := range []*ty.Ty{inner, boxU32, outer} {
		e.needsDrop[t] = true
	}
	// Drop glue bodies: Outer drops its fields; Inner calls its Drop impl;
	// MyBox<u32> frees its allocation.
	e.shim(ty.InstanceKind{Tag: ty.InstDropGlue, Def: dg, Ty: outer}).drop(inner).drop(boxU32).drop(ty.Types.U32).ret()
	e.shim(ty.InstanceKind{Tag: ty.InstDropGlue, Def: dg, Ty: inner}).call(fnOp(innerDrop[0])).ret()
	e.shim(ty.InstanceKind{Tag: ty.InstDropGlue, Def: dg, Ty: boxU32}).call(fnOp(dealloc, ty.Types.U32)).ret()
	e.body(main).drop(outer).ret()

	c := e.collect(cfg)
	e.noErrors(c)
	e.wantItems(c, want(
		"fn core::drop_glue::<Outer> - shim(Some(Outer))",
		"fn core::drop_glue::<Inner> - shim(Some(Inner))",
		"fn core::drop_glue::<core::MyBox<u32>> - shim(Some(core::MyBox<u32>))",
		"fn <Inner as core::Drop>::drop",
		"fn core::box_free::<u32>",
	)...)
}

func TestStaticsWithRelocations(t *testing.T) {
	e, main, cfg := binEnv(t, "dep")
	e.body(main).ret()
	dropGlueLang(e)
	foo, _ := e.fn(0, "foo")
	bar, _ := e.fn(0, "bar")
	e.body(foo).ret()
	e.body(bar).ret()
	s := ty.NewAdt(e.strct(0, "S"), ty.GenericArgs{})
	dynSub, _, methods := vtableWorld(e, s)

	// extern "C" { static E: u8; }
	fm := e.free(e.def(e.roots[0], ty.DPForeignMod, "", base.DefForeignMod))
	ext := e.def(fm, ty.DPValueNs, "E", base.DefStatic)
	e.typeOf[ext] = ty.Types.U8

	b := e.static(2, "B", ty.NewImmRef(ty.Types.U8), nil)
	nested := e.memAlloc(e.memWithPtrs(e.fnAlloc(ty.NewInstance(bar, ty.GenericArgs{}))))
	vt := e.tcx.AllocMap().ReserveAndSetVTableAlloc(s, dynSub.Preds(), 0)
	e.statics[b] = e.memWithPtrs(e.fnAlloc(ty.NewInstance(foo, ty.GenericArgs{})), nested, vt)
	a := e.static(0, "A", ty.NewImmRef(ty.Types.U8), nil)
	e.statics[a] = e.memWithPtrs(e.staticAlloc(b), e.staticAlloc(ext))
	// B points back to A: a cycle through statics.
	e.statics[b] = e.memWithPtrs(e.fnAlloc(ty.NewInstance(foo, ty.GenericArgs{})), nested, vt, e.staticAlloc(a))
	// A static of a dependency crate nobody references is not collected.
	e.static(2, "UNUSED", ty.Types.U8, nil)

	c := e.collect(cfg)
	e.noErrors(c)
	e.wantItems(c, want(append(methods, "static A", "static dep::B", "fn foo", "fn bar")...)...)
	if !slices.Equal(c.Foreign, []base.DefId{ext}) {
		t.Errorf("foreign = %v, want E", c.Foreign)
	}
}

func TestConstsContainingFnPointers(t *testing.T) {
	e, main, cfg := binEnv(t)
	f1, _ := e.fn(0, "f1")
	f2, _ := e.fn(0, "f2")
	e.body(f1).ret()
	e.body(f2).ret()
	fnPtr := ty.NewFnPtr(ty.NewFnSig(nil, ty.Types.Unit, false, ty.Safe, ty.AbiRust))
	// const K: &fn() = &(f2 as fn());
	k := e.free(e.def(e.roots[0], ty.DPValueNs, "K", base.DefConst))
	e.typeOf[k] = ty.NewImmRef(fnPtr)
	e.consts[k] = mir.IndirectValue(e.memAlloc(e.memWithPtrs(e.memAlloc(e.memWithPtrs(e.fnAlloc(ty.NewInstance(f2, ty.GenericArgs{})))))), 0)
	kOp := mir.ConstantOf(&mir.ConstOperand{Const: mir.UnevaluatedOf(mir.UnevaluatedConst{Def: k}, ty.NewImmRef(fnPtr))})
	// A required constant that fails to evaluate.
	bad := e.free(e.def(e.roots[0], ty.DPValueNs, "BAD", base.DefConst))
	e.typeOf[bad] = ty.Types.U8
	e.constErrs[bad] = "attempt to divide by zero"
	fb := e.body(main).
		assign(fnPtr, &mir.Use{Operand: ptrConst(e.fnAlloc(ty.NewInstance(f1, ty.GenericArgs{})), fnPtr)}).
		assign(ty.NewImmRef(fnPtr), &mir.Use{Operand: kOp}).ret()
	fb.body.RequiredConsts = append(fb.body.RequiredConsts, mir.ConstOperand{Const: mir.UnevaluatedOf(mir.UnevaluatedConst{Def: bad}, ty.Types.U8)})

	c := e.collect(cfg)
	e.wantItems(c, want("fn f1", "fn f2")...)
	if len(c.Errors) != 1 || !strings.Contains(c.Errors[0].Msg, "attempt to divide by zero") {
		t.Errorf("errors = %v", c.Errors)
	}
}

func TestIntrinsics(t *testing.T) {
	e, main, cfg := binEnv(t)
	e.langFn(1, middle.LangItemPanicNounwind, "panic_nounwind")
	fallback, fbT := e.fn(1, "with_fallback", "T")
	e.intrinsics[fallback] = &ty.IntrinsicDef{Name: "with_fallback"}
	helper, _ := e.fn(1, "fallback_helper", "T")
	e.body(helper).ret()
	e.body(fallback).call(fnOp(helper, fbT[0])).ret()
	must, _ := e.fn(1, "must_override", "T")
	e.intrinsics[must] = &ty.IntrinsicDef{Name: "must_override", MustBeOverridden: true}
	repl, _ := e.fn(1, "replaced", "T")
	e.intrinsics[repl] = &ty.IntrinsicDef{Name: "replaced"}
	e.replaced["replaced"] = true
	inh, _ := e.fn(1, "assert_inhabited", "T")
	e.intrinsics[inh] = &ty.IntrinsicDef{Name: "assert_inhabited", MustBeOverridden: true}
	e.body(main).call(fnOp(fallback, ty.Types.I32)).call(fnOp(must, ty.Types.I32)).
		call(fnOp(repl, ty.Types.I32)).call(fnOp(inh, ty.Types.I32)).ret()
	c := e.collect(cfg)
	e.noErrors(c)
	e.wantItems(c, want("fn core::with_fallback::<i32>", "fn core::fallback_helper::<i32>", "fn core::panic_nounwind")...)
}

func TestAssertAndTerminatePanics(t *testing.T) {
	e, main, cfg := binEnv(t)
	e.langFn(1, middle.LangItemPanicBoundsCheck, "panic_bounds_check")
	e.langFn(1, middle.LangItemPanicAddOverflow, "panic_const_add_overflow")
	e.langFn(1, middle.LangItemPanicCannotUnwind, "panic_cannot_unwind")
	e.langFn(1, middle.LangItemPanicInCleanup, "panic_in_cleanup")
	f, _ := e.fn(0, "f")
	e.body(f).ret()
	b := e.body(main)
	b.term(&mir.Assert{Cond: mir.ConstantOf(&mir.ConstOperand{Const: mir.BoolConst(true)}), Expected: true, Msg: &mir.AssertKind{Kind: mir.AssertBoundsCheck}, Target: b.next()})
	b.term(&mir.Assert{Cond: mir.ConstantOf(&mir.ConstOperand{Const: mir.BoolConst(true)}), Expected: true, Msg: &mir.AssertKind{Kind: mir.AssertOverflow, Op: mir.BinAdd}, Target: b.next()})
	dest := b.local(ty.Types.Unit)
	b.term(&mir.Call{Func: fnOp(f), Destination: mir.PlaceFromLocal(dest), Target: b.next(), Unwind: mir.UnwindActionTerminate(mir.TerminateAbi)})
	b.ret()
	// An unreachable block (no edge to it) is not scanned.
	b.term(&mir.UnwindTerminate{Reason: mir.TerminateInCleanup})
	c := e.collect(cfg)
	e.noErrors(c)
	e.wantItems(c, want("fn f", "fn core::panic_bounds_check", "fn core::panic_const_add_overflow", "fn core::panic_cannot_unwind")...)
}

func TestPolymorphicRecursionHitsLimit(t *testing.T) {
	e, main, cfg := binEnv(t)
	e.crateAttrNameValue(0, "recursion_limit", "10")
	f, fT := e.fn(0, "f", "T")
	e.body(f).call(fnOp(f, ty.NewTup(fT[0]))).ret()
	e.body(main).call(fnOp(f, ty.Types.U8)).ret()
	c := e.collect(cfg)
	if len(c.Errors) != 1 || !strings.Contains(c.Errors[0].Msg, "reached the recursion limit while instantiating `f::<") {
		t.Fatalf("errors = %v", c.Errors)
	}
	// 11 levels (depth 0..10) were collected before the limit tripped.
	n := 0
	for _, s := range e.itemStrings(c) {
		if strings.HasPrefix(s, "fn f::") {
			n++
		}
	}
	if n != 11 {
		t.Errorf("collected %d instances of f, want 11", n)
	}
}

func (e *env) crateAttrNameValue(c base.CrateNum, name, val string) {
	r := e.roots[c]
	e.synAttrs[r] = append(e.synAttrs[r], syntax.MkAttrNameValueStr(&e.attrIDs, syntax.AttrInner, name, val, base.Span{}, base.Edition2021))
}

func TestAsmSymAndThreadLocal(t *testing.T) {
	e, main, cfg := binEnv(t)
	f, _ := e.fn(0, "asm_target")
	e.body(f).ret()
	st := e.static(1, "ASM_STATIC", ty.Types.U8, nil)
	tl := e.static(1, "TLS", ty.Types.U8, nil)
	e.cgAttrs[tl] = &middle.CodegenFnAttrs{Flags: middle.AttrThreadLocal}
	b := e.body(main)
	b.term(&mir.InlineAsm{Operands: []mir.InlineAsmOperand{
		{Kind: mir.AsmOpSymFn, Const: &mir.ConstOperand{Const: mir.ZeroSizedConst(fnTy(f))}},
		{Kind: mir.AsmOpSymStatic, Def: st},
	}, Targets: []mir.BasicBlock{b.next()}, Unwind: mir.UnwindActionUnreachable})
	b.assign(ty.NewImmRef(ty.Types.U8), &mir.ThreadLocalRef{Def: tl}).ret()
	c := e.collect(cfg)
	e.noErrors(c)
	e.wantItems(c, want("fn asm_target", "static core::ASM_STATIC", "static core::TLS")...)
}
