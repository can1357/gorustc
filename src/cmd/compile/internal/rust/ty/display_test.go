package ty

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
)

// displayWorld builds, in a mock definition table, the std and local items
// testdata/display.rs uses, with the visible_parent_map and
// trimmed_def_paths entries rustc computes for them, and returns the types
// of its `let vNN` bindings: the expression type (what
// -Zunpretty=hir,typed prints) and the MIR local type (opaque types
// revealed; what -Zunpretty=mir prints). A nil type skips the column.
type displayCase struct{ hir, mir *Ty }

type displayWorld struct {
	*mockEnv
	src   *base.SourceFile
	lines []string
}

// spanOf returns the span of the first occurrence of sub on the first line
// of display.rs containing marker.
func (w *displayWorld) spanOf(marker, sub string) base.Span {
	for i, l := range w.lines {
		if strings.Contains(l, marker) {
			c := strings.Index(l, sub)
			if c < 0 {
				panic("spanOf: " + sub + " not on line of " + marker)
			}
			off := 0
			for _, pl := range w.lines[:i] {
				off += len(pl) + 1
			}
			lo := w.src.Start + base.Pos(off+c)
			return base.Span{Lo: lo, Hi: lo + base.Pos(len(sub))}
		}
	}
	panic("spanOf: no line with " + marker)
}

func newDisplayWorld(t *testing.T) (*displayWorld, map[string]displayCase) {
	src, err := os.ReadFile("testdata/display.rs")
	if err != nil {
		t.Fatal(err)
	}
	sm := base.NewSourceMap()
	w := &displayWorld{mockEnv: newMockEnv(), src: sm.AddFile("display.rs", src, 3, base.Edition2024)}
	w.lines = strings.Split(string(src), "\n")
	e := w.mockEnv
	e.spanFn = func(sp base.Span) string {
		l1, c1 := w.src.LineCol(sp.Lo)
		l2, c2 := w.src.LineCol(sp.Hi)
		return fmt.Sprintf("display.rs:%d:%d: %d:%d", l1, c1, l2, c2)
	}
	e.crate("core")
	e.crate("alloc")
	std := e.crate("std")
	local := e.crate("display")
	e.local = local.Krate

	vis := func(d, parent base.DefId, name string) { e.visible[d] = VisibleParent{Parent: parent, Name: name} }
	// mod registers a std-visible module path: crate::a::b re-exported
	// as std::name (or a std module itself).
	stdMod := func(p, name string) base.DefId {
		d := e.path(p, DPTypeNs)
		e.md(d).kind = base.DefMod
		vis(d, std, name)
		return d
	}
	item := func(d, visParent base.DefId, name string, trimmed bool) base.DefId {
		vis(d, visParent, name)
		if trimmed {
			e.trimmed[d] = e.md(d).key.Data.Data.Name
		}
		return d
	}
	adt := func(p string, kind AdtKind, visParent base.DefId, name string, trimmed bool, ps ...pspec) base.DefId {
		return item(e.adt(p, kind, ps...), visParent, name, trimmed)
	}
	trait := func(p string, visParent base.DefId, name string, trimmed bool, ps ...pspec) base.DefId {
		return item(e.trait(p, ps...), visParent, name, trimmed)
	}

	coreOps := stdMod("core::ops", "ops")
	coreIter := stdMod("core::iter", "iter")
	coreMarker := stdMod("core::marker", "marker")
	coreFmt := stdMod("core::fmt", "fmt")
	coreFuture := stdMod("core::future", "future")
	coreCell := stdMod("core::cell", "cell")
	coreOption := stdMod("core::option", "option")
	coreResult := stdMod("core::result", "result")
	coreNum := stdMod("core::num", "num")
	corePin := stdMod("core::pin", "pin")
	coreStr := stdMod("core::str", "str")
	allocVec := stdMod("alloc::vec", "vec")
	allocString := stdMod("alloc::string", "string")
	allocBoxed := stdMod("alloc::boxed", "boxed")
	allocRc := stdMod("alloc::rc", "rc")
	allocBorrow := stdMod("alloc::borrow", "borrow")
	stdColl := stdMod("std::collections", "")
	stdPath := stdMod("std::path", "")
	stdSync := stdMod("std::sync", "")
	stdIo := stdMod("std::io", "")

	global := e.ty(e.adt("alloc::alloc::Global", AdtStruct))
	vec := adt("alloc::vec::Vec", AdtStruct, allocVec, "", true, tp("T"), tpd("A", global))
	str := adt("alloc::string::String", AdtStruct, allocString, "", true)
	randomState := e.ty(e.adt("std::hash::random::RandomState", AdtStruct))
	hashMap := adt("std::collections::hash::map::HashMap", AdtStruct, stdColl, "HashMap", true, tp("K"), tp("V"), tpd("S", randomState))
	option := adt("core::option::Option", AdtEnum, coreOption, "", true, tp("T"))
	result := adt("core::result::Result", AdtEnum, coreResult, "", true, tp("T"), tp("E"))
	box := adt("alloc::boxed::Box", AdtStruct, allocBoxed, "", true, tp("T"), tpd("A", global))
	rc := adt("alloc::rcs::rc::Rc", AdtStruct, allocRc, "Rc", true, tp("T"), tpd("A", global))
	refCell := adt("core::cell::RefCell", AdtStruct, coreCell, "", true, tp("T"))
	rangeD := adt("core::ops::range::Range", AdtStruct, coreOps, "Range", false, tp("Idx"))
	intoIter := adt("alloc::vec::into_iter::IntoIter", AdtStruct, allocVec, "IntoIter", false, tp("T"), tpd("A", global))
	btree := adt("alloc::collections::btree::map::BTreeMap", AdtStruct, stdColl, "BTreeMap", true, tp("K"), tp("V"), tpd("A", global))
	pathBuf := adt("std::path::PathBuf", AdtStruct, stdPath, "", true)
	arc := adt("alloc::sync::Arc", AdtStruct, stdSync, "Arc", true, tp("T"), tpd("A", global))
	mutex := adt("std::sync::poison::mutex::Mutex", AdtStruct, stdSync, "Mutex", false, tp("T"))
	ioError := adt("std::io::error::Error", AdtStruct, stdIo, "Error", false)
	fmtError := adt("core::fmt::Error", AdtStruct, coreFmt, "", false)
	nonZero := adt("core::num::nonzero::NonZero", AdtStruct, coreNum, "NonZero", true, tp("T"))
	cell := adt("core::cell::Cell", AdtStruct, coreCell, "", true, tp("T"))
	phantom := adt("core::marker::PhantomData", AdtStruct, coreMarker, "", true, tp("T"))
	mapD := adt("core::iter::adapters::map::Map", AdtStruct, coreIter, "Map", true, tp("I"), tp("F"))
	pin := adt("core::pin::Pin", AdtStruct, corePin, "", true, tp("Ptr"))
	chars := adt("core::str::iter::Chars", AdtStruct, coreStr, "Chars", true)
	e.GenericsOf(chars).OwnLifetimes = 1
	cow := adt("alloc::borrow::Cow", AdtEnum, allocBorrow, "", true, tp("B"))
	e.GenericsOf(cow).OwnLifetimes = 1

	iterator := trait("core::iter::traits::iterator::Iterator", coreIter, "Iterator", true)
	itemD := e.assocTy(iterator, "Item")
	future := trait("core::future::future::Future", coreFuture, "Future", true)
	futOutput := e.assocTy(future, "Output")
	debug := trait("core::fmt::Debug", coreFmt, "", true)
	display := trait("core::fmt::Display", coreFmt, "", true)
	send := trait("core::marker::Send", coreMarker, "", true)
	sync := trait("core::marker::Sync", coreMarker, "", true)
	sized := trait("core::marker::Sized", coreMarker, "", true)
	e.autos[send], e.autos[sync] = true, true
	e.langNames[sized] = "sized"
	fnOnce := trait("core::ops::function::FnOnce", coreOps, "FnOnce", true, tp("Args"))
	fnOnceOutput := e.assocTy(fnOnce, "Output")
	fnMut := trait("core::ops::function::FnMut", coreOps, "FnMut", true, tp("Args"))
	fnT := trait("core::ops::function::Fn", coreOps, "Fn", true, tp("Args"))
	e.fnTraits[fnT], e.fnTraits[fnMut], e.fnTraits[fnOnce] = ClosureFn, ClosureFnMut, ClosureFnOnce
	asyncFnOnce := trait("core::ops::async_function::AsyncFnOnce", coreOps, "AsyncFnOnce", true, tp("Args"))
	asyncFnOnceOutput := e.assocTy(asyncFnOnce, "Output")
	asyncFn := trait("core::ops::async_function::AsyncFn", coreOps, "AsyncFn", true, tp("Args"))
	asyncFnMut := trait("core::ops::async_function::AsyncFnMut", coreOps, "AsyncFnMut", true, tp("Args"))
	e.asyncFn[asyncFn], e.asyncFn[asyncFnMut], e.asyncFn[asyncFnOnce] = ClosureFn, ClosureFnMut, ClosureFnOnce

	// Local items.
	m := e.child(local, DPTypeNs, "m")
	e.md(m).kind = base.DefMod
	sD := e.adtIn(m, "S", AdtStruct, tp("T"))
	e.adtDef(sD).Variants[0].HasCtor = true
	sCtor := e.child(sD, DPCtor, "")
	e.adtDef(sD).Variants[0].CtorDef = sCtor
	e.setGenerics(sCtor, sD, false)
	e.trimmed[sD] = "S"
	enumE := e.adtIn(local, "E", AdtEnum)
	e.trimmed[enumE] = "E"
	e.variant(enumE, "A", base.CtorConst, true)
	e.variant(enumE, "B", base.CtorFn, true, "0")
	eB := e.adtDef(enumE).Variants[1].CtorDef

	fn := func(parent base.DefId, name string, sig *FnSig, ps ...pspec) base.DefId {
		d := e.child(parent, DPValueNs, name)
		e.setGenerics(d, base.NoDef, false, ps...)
		e.md(d).fnSig = sig
		e.trimmed[d] = name
		return d
	}
	sig := func(in []*Ty, out *Ty) *FnSig { return NewFnSig(in, out, false, Safe, AbiRust) }
	u8, u16, i32 := Types.U8, Types.U16, Types.I32
	e.md(sCtor).fnSig = sig([]*Ty{NewParam(0, "T")}, e.ty(sD, T(NewParam(0, "T"))))
	e.md(eB).fnSig = sig([]*Ty{u8}, e.ty(enumE))
	e.setGenerics(eB, enumE, false)

	self := Types.SelfParam
	clause := func(trait base.DefId, args ...GenericArg) SpannedPredicate {
		return SpannedPredicate{Pred: TraitRef{Def: trait, Args: NewArgs(args...)}.ToPredicate()}
	}
	proj := func(assoc base.DefId, term *Ty, args ...GenericArg) SpannedPredicate {
		return SpannedPredicate{Pred: NewProjectionPredicate(ProjectionPredicate{
			Alias: AliasTerm{Kind: ProjectionTy, Def: assoc, Args: NewArgs(args...)}, Term: TypeTerm(term)})}
	}
	// opaque declares `impl Bounds` returned by fn (bounds on Self = the
	// opaque, written with SelfParam and substituted by the test).
	opaque := func(owner base.DefId, bounds ...SpannedPredicate) *Ty {
		d := e.child(owner, DPOpaqueTy, "")
		var out []SpannedPredicate
		op := NewOpaque(d, GenericArgs{})
		for _, b := range bounds {
			out = append(out, SpannedPredicate{Pred: b.Pred.FoldWith(&BottomUpFolder{TyOp: func(t *Ty) *Ty {
				if t == self {
					return op
				}
				return t
			}})})
		}
		e.md(d).itemBounds = out
		return op
	}
	closure := func(owner base.DefId, marker, head string) base.DefId {
		d := e.child(owner, DPClosure, "")
		e.md(d).span = w.spanOf(marker, head)
		return d
	}
	coroutine := func(owner base.DefId, ck CoroutineKind, marker, head string) base.DefId {
		d := closure(owner, marker, head)
		e.md(d).coroutine = ck
		return d
	}
	unit := Types.Unit
	asyncBlock := CoroutineKind{Tag: DesugaredCoroutine, Desugaring: DesugarAsync, Source: SourceBlock}
	coArgs := func(ret *Ty) GenericArgs { return NewCoroutineArgs(GenericArgs{}, unit, unit, unit, ret, unit).Args }
	clArgs := func(in []*Ty, out *Ty) GenericArgs {
		return NewClosureArgs(GenericArgs{}, Types.I8, NewFnPtr(sig([]*Ty{NewTup(in...)}, out)), unit).Args
	}

	mk := fn(m, "mk", nil)
	mkOpaque := opaque(mk, clause(iterator, T(self)), proj(itemD, u8, T(self)), clause(sized, T(self)))
	e.md(mk).fnSig = sig(nil, mkOpaque)
	trD := e.child(local, DPTypeNs, "Tr")
	e.md(trD).kind = base.DefTrait
	e.setGenerics(trD, base.NoDef, true, tp("Self"))
	rpititD := e.child(trD, DPAnonAssocTy, "it")
	e.setGenerics(rpititD, trD, true)
	e.md(rpititD).itemBounds = []SpannedPredicate{
		clause(iterator, T(NewProjection(rpititD, NewArgs(T(self))))),
		proj(itemD, u8, T(NewProjection(rpititD, NewArgs(T(self))))),
		clause(sized, T(NewProjection(rpititD, NewArgs(T(self))))),
	}
	aliasD := e.child(local, DPTypeNs, "Alias")
	e.md(aliasD).kind = base.DefTyAlias
	aliasOpaque := opaque(aliasD, clause(debug, T(self)), clause(sized, T(self)))
	e.md(aliasD).typeOf = aliasOpaque
	foo := fn(local, "foo", sig([]*Ty{u8}, u8))
	gener := fn(local, "gener", sig([]*Ty{NewParam(0, "T")}, unit), tp("T"))
	af := fn(local, "af", nil)
	afOpaque := opaque(af, clause(future, T(self)), proj(futOutput, u8, T(self)), clause(sized, T(self)))
	afBody := coroutine(af, CoroutineKind{Tag: DesugaredCoroutine, Desugaring: DesugarAsync, Source: SourceFn}, "async fn af", "{ 1 }")
	opqFn := fn(local, "opq_fn", nil)
	tupI32 := NewTup(i32)
	opqFnTy := opaque(opqFn, clause(fnT, T(self), T(tupI32)), proj(fnOnceOutput, i32, T(self), T(tupI32)), clause(sized, T(self)))
	opqFnClo := closure(opqFn, "fn opq_fn()", "|x|")
	opqFnSend := fn(local, "opq_fn_send", nil)
	opqFnSendTy := opaque(opqFnSend, clause(fnT, T(self), T(unit)), proj(fnOnceOutput, unit, T(self), T(unit)), clause(send, T(self)), clause(sized, T(self)))
	opqFnSendClo := closure(opqFnSend, "fn opq_fn_send()", "||")
	opqFnMut := fn(local, "opq_fnmut", nil)
	tupU8 := NewTup(u8)
	opqFnMutTy := opaque(opqFnMut, clause(fnMut, T(self), T(tupU8)), proj(fnOnceOutput, Types.Bool, T(self), T(tupU8)), clause(sized, T(self)))
	opqFnMutClo := closure(opqFnMut, "fn opq_fnmut()", "|x|")
	opqDbg := fn(local, "opq_debug_send", nil)
	opqDbgTy := opaque(opqDbg, clause(debug, T(self)), clause(send, T(self)), clause(sized, T(self)))
	opqAsyncFn := fn(local, "opq_asyncfn", nil)
	opqAsyncFnTy := opaque(opqAsyncFn, clause(asyncFn, T(self), T(unit)), proj(asyncFnOnceOutput, u8, T(self), T(unit)), clause(sized, T(self)))
	opqAsyncFnClo := closure(opqAsyncFn, "fn opq_asyncfn()", "async ||")
	e.md(opqAsyncFnClo).coroutineFor = coroutine(opqAsyncFnClo, CoroutineKind{Tag: DesugaredCoroutine, Desugaring: DesugarAsync, Source: SourceClosure}, "fn opq_asyncfn()", "1")
	opqFut := fn(local, "opq_fut", nil)
	opqFutTy := opaque(opqFut, clause(future, T(self)), proj(futOutput, u8, T(self)), clause(sized, T(self)))
	opqFutBody := coroutine(opqFut, asyncBlock, "fn opq_fut()", "async")
	rpitit := fn(local, "rpitit", nil, tp("T"))

	mainFn := fn(local, "main", sig(nil, unit))
	c06 := closure(mainFn, "let v06", "|x|")
	c10 := closure(mainFn, "let v10", "|x: u8|")
	c11 := coroutine(mainFn, asyncBlock, "let v11", "async")
	c21 := closure(mainFn, "let v21", "async |x: u8|")
	e.md(c21).coroutineFor = coroutine(c21, CoroutineKind{Tag: DesugaredCoroutine, Desugaring: DesugarAsync, Source: SourceClosure}, "let v21", "x;")
	c22 := coroutine(mainFn, CoroutineKind{Tag: PlainCoroutine, Movability: Movable}, "let v22", "||")
	c42 := closure(mainFn, "let v42", "|x|")
	c43 := coroutine(mainFn, asyncBlock, "let v43", "async")
	c47 := coroutine(mainFn, CoroutineKind{Tag: PlainCoroutine, Movability: Static}, "let v47", "static ||")

	implVec := e.child(allocVec, DPImpl, "")
	e.setGenerics(implVec, base.NoDef, false, tp("T"))
	e.md(implVec).typeOf = e.ty(vec, T(NewParam(0, "T")), T(global))
	vecNew := e.child(implVec, DPValueNs, "new")
	e.setGenerics(vecNew, implVec, false)
	e.md(vecNew).fnSig = sig(nil, e.ty(vec, T(NewParam(0, "T")), T(global)))

	vecOf := func(t *Ty) *Ty { return e.ty(vec, T(t), T(global)) }
	boxOf := func(t *Ty) *Ty { return e.ty(box, T(t), T(global)) }
	str_ := e.ty(str)
	rangeU8 := e.ty(rangeD, T(u8))
	exTr := func(d base.DefId, args ...GenericArg) ExistentialPredicate {
		return ExTraitPred(ExistentialTraitRef{Def: d, Args: NewArgs(args...)})
	}
	exProj := func(d base.DefId, term *Ty, args ...GenericArg) ExistentialPredicate {
		return ExProjectionPred(ExistentialProjection{Def: d, Args: NewArgs(args...), Term: TypeTerm(term)})
	}
	dyn := func(ps ...ExistentialPredicate) *Ty { return NewDynamic(NewExistentialPredicates(ps...)) }
	optOf := func(t *Ty) *Ty { return e.ty(option, T(t)) }
	futOf := func(t *Ty) *Ty { return dyn(exTr(future), exProj(futOutput, t)) }

	cases := map[string]displayCase{
		"v01": {vecOf(i32), vecOf(i32)},
		"v02": {e.ty(hashMap, T(str_), T(vecOf(u8)), T(randomState)), e.ty(hashMap, T(str_), T(vecOf(u8)), T(randomState))},
		"v03": {optOf(Types.StaticStr), optOf(Types.StaticStr)},
		"v04": {e.ty(result, T(u8), T(str_)), e.ty(result, T(u8), T(str_))},
		"v05": {boxOf(rangeU8), boxOf(dyn(exTr(iterator), exProj(itemD, u8)))},
		"v06": {boxOf(NewClosure(c06, clArgs([]*Ty{i32}, i32))),
			boxOf(dyn(exTr(fnT, T(tupI32)), exProj(fnOnceOutput, i32, T(tupI32)), ExAutoTraitPred(send)))},
		"v07": {e.ty(rc, T(e.ty(refCell, T(u8))), T(global)), e.ty(rc, T(e.ty(refCell, T(u8))), T(global))},
		"v08": {rangeU8, rangeU8},
		"v09": {e.ty(sD, T(u16)), e.ty(sD, T(u16))},
		"v10": {NewClosure(c10, clArgs([]*Ty{u8}, u8)), NewClosure(c10, clArgs([]*Ty{u8}, u8))},
		"v11": {NewCoroutine(c11, coArgs(i32)), NewCoroutine(c11, coArgs(i32))},
		"v12": {mkOpaque, rangeU8},
		"v13": {opqFnTy, NewClosure(opqFnClo, clArgs([]*Ty{i32}, i32))},
		"v14": {opqFnSendTy, NewClosure(opqFnSendClo, clArgs(nil, unit))},
		"v15": {opqFnMutTy, NewClosure(opqFnMutClo, clArgs([]*Ty{u8}, Types.Bool))},
		"v16": {opqDbgTy, u8},
		"v17": {afOpaque, NewCoroutine(afBody, coArgs(u8))},
		"v18": {opqAsyncFnTy, NewCoroutineClosure(opqAsyncFnClo, NewCoroutineClosureArgs(GenericArgs{}, Types.I8, unit, unit, unit).Args)},
		"v19": {opqFutTy, NewCoroutine(opqFutBody, coArgs(u8))},
		"v20": {aliasOpaque, u8},
		"v21": {NewCoroutineClosure(c21, NewCoroutineClosureArgs(GenericArgs{}, Types.I8, unit, unit, unit).Args), nil},
		"v22": {nil, NewCoroutine(c22, coArgs(unit))},
		"v23": {NewFnDef(foo, GenericArgs{}), NewFnPtr(sig([]*Ty{u8}, u8))},
		"v24": {NewFnDef(foo, GenericArgs{}), nil},
		"v25": {NewFnDef(gener, NewArgs(T(u8))), nil},
		"v26": {NewFnDef(vecNew, NewArgs(T(u8))), nil},
		"v27": {NewTup(i32, str_), NewTup(i32, str_)},
		"v28": {NewArrayUsize(vecOf(u8), 3), NewArrayUsize(vecOf(u8), 3)},
		"v29": {boxOf(e.ty(intoIter, T(str_), T(global))),
			boxOf(dyn(exTr(iterator), exProj(itemD, str_), ExAutoTraitPred(sync), ExAutoTraitPred(send)))},
		"v30": {NewImmRef(u8), NewImmRef(dyn(exTr(display)))},
		"v31": {e.ty(btree, T(u8), T(u8), T(global)), e.ty(btree, T(u8), T(u8), T(global))},
		"v32": {e.ty(pathBuf), e.ty(pathBuf)},
		"v33": {e.ty(arc, T(e.ty(mutex, T(u8))), T(global)), e.ty(arc, T(e.ty(mutex, T(u8))), T(global))},
		"v34": {e.ty(ioError), e.ty(ioError)},
		"v35": {e.ty(result, T(unit), T(e.ty(fmtError))), e.ty(result, T(unit), T(e.ty(fmtError)))},
		"v36": {e.ty(nonZero, T(Types.U32)), e.ty(nonZero, T(Types.U32))},
		"v37": {e.ty(cell, T(u8)), e.ty(cell, T(u8))},
		"v38": {optOf(NewFnPtr(sig([]*Ty{u8}, unit))), optOf(NewFnPtr(sig([]*Ty{u8}, unit)))},
		"v39": {e.ty(enumE), e.ty(enumE)},
		"v40": {NewProjection(rpititD, NewArgs(T(NewParam(0, "T")))), NewProjection(rpititD, NewArgs(T(NewParam(0, "T"))))},
		"v41": {e.ty(phantom, T(u8)), nil},
		"v42": {e.ty(mapD, T(rangeU8), T(NewClosure(c42, clArgs([]*Ty{u8}, u8)))),
			e.ty(mapD, T(rangeU8), T(NewClosure(c42, clArgs([]*Ty{u8}, u8))))},
		"v43": {e.ty(pin, T(boxOf(NewCoroutine(c43, coArgs(unit))))), e.ty(pin, T(boxOf(futOf(unit))))},
		"v44": {NewFnDef(eB, GenericArgs{}), nil},
		"v45": {NewFnDef(sCtor, NewArgs(T(u8))), nil},
		"v46": {optOf(boxOf(dyn(exTr(debug), ExAutoTraitPred(send)))), optOf(boxOf(dyn(exTr(debug), ExAutoTraitPred(send))))},
		"v47": {nil, NewCoroutine(c47, coArgs(unit))},
		"v48": {NewImmRef(Types.U8Slice), NewImmPtr(Types.U8Slice)},
		"v49": {e.ty(chars), e.ty(chars)},
		"v50": {e.ty(cow, T(Types.Str)), e.ty(cow, T(Types.Str))},
	}
	_ = rpitit
	return w, cases
}

// TestDisplayMatchesRustc compares the Display (trimmed) and no-trimmed
// styles against rustc's -Zunpretty=hir,typed and -Zunpretty=mir output for
// testdata/display.rs (see testdata/regen_display.sh).
func TestDisplayMatchesRustc(t *testing.T) {
	golden, err := os.ReadFile("testdata/display.golden")
	if err != nil {
		t.Fatal(err)
	}
	w, cases := newDisplayWorld(t)
	checked := 0
	for _, line := range strings.Split(strings.TrimRight(string(golden), "\n"), "\n") {
		f := strings.Split(line, "\t")
		name, hirWant, mirWant := f[0], f[1], f[2]
		c, ok := cases[name]
		if !ok {
			t.Errorf("%s: no test case", name)
			continue
		}
		if c.hir != nil {
			checked++
			if got := DisplayStyle.Ty(w, c.hir); got != hirWant {
				t.Errorf("%s: Display = %q, want %q", name, got, hirWant)
			}
		}
		if c.mir != nil {
			checked++
			if got := Print(w, c.mir); got != mirWant {
				t.Errorf("%s: no-trimmed = %q, want %q", name, got, mirWant)
			}
		}
	}
	if checked < 80 || testing.Verbose() {
		t.Logf("%d comparisons", checked)
	}
	if checked < 80 {
		t.Errorf("only %d comparisons", checked)
	}
}

// TestPrintStyles covers the path styles on one upstream type.
func TestPrintStyles(t *testing.T) {
	w, cases := newDisplayWorld(t)
	v := cases["v01"].hir
	for _, c := range []struct {
		style PrintStyle
		want  string
	}{
		{DisplayStyle, "Vec<i32>"},
		{NoTrimmedStyle, "std::vec::Vec<i32>"},
		{PrintStyle{NoVisiblePaths: true}, "alloc::vec::Vec<i32>"},
	} {
		if got := c.style.Ty(w, v); got != c.want {
			t.Errorf("%+v: %q, want %q", c.style, got, c.want)
		}
	}
	if got := TypeName(w, v); got != "alloc::vec::Vec<i32>" {
		t.Errorf("TypeName = %q", got)
	}
	// Local impls print as `<impl at ..>` in the MIR-header style.
	local := w.crate("display")
	impl := w.child(local, DPImpl, "")
	w.md(impl).span = w.spanOf("pub enum E", "pub enum E")
	f := w.child(impl, DPValueNs, "f")
	if got := (PrintStyle{ForcedImplFilenameLine: true}).DefPath(w, f, GenericArgs{}); got != "<impl at display.rs:12:1: 12:11>::f" {
		t.Errorf("forced impl filename = %q", got)
	}
	// A method whose only own parameters are lifetimes, under a generic
	// parent: the full counts (lifetimes included) end the recursion.
	vecImpl := w.child(w.crate("alloc"), DPImpl, "")
	w.setGenerics(vecImpl, base.NoDef, false, tp("T"))
	w.md(vecImpl).typeOf = NewParam(0, "T")
	early := w.child(vecImpl, DPValueNs, "early")
	w.setGenerics(early, vecImpl, false)
	w.GenericsOf(early).OwnLifetimes = 1
	w.md(early).fnSig = NewFnSig(nil, Types.U8, false, Safe, AbiRust)
	if got := NoTrimmedStyle.Ty(w, NewFnDef(early, NewArgs(T(Types.I32)))); got != "fn() -> u8 {alloc::<impl i32>::early::<'_>}" {
		t.Errorf("lifetime-only method = %q", got)
	}
	// Empty args are def_path_str: no `'_`, visible paths apply.
	if got := NoTrimmedStyle.DefPath(w, w.path("core::str::iter::Chars", DPTypeNs), GenericArgs{}); got != "std::str::Chars" {
		t.Errorf("DefPath with empty args = %q", got)
	}
	if got := NoTrimmedStyle.DefPath(w, early, GenericArgs{}); got != "alloc::<impl T>::early" {
		t.Errorf("lifetime-only method path = %q", got)
	}
	// Impl headers without lifetime parameters print their regions as
	// 'static (rustc does not erase them); defaults are dropped after
	// instantiating the header with the path's arguments.
	g2 := w.ty(w.adt("alloc::alloc::G2", AdtStruct))
	bx := w.adt("alloc::boxed::Bx", AdtStruct, tp("T"), tpd("A", g2))
	anyTr := w.trait("core::any::Any2")
	dynAny := NewDynamic(NewExistentialPredicates(ExTraitPred(ExistentialTraitRef{Def: anyTr})))
	bxImpl := w.child(w.crate("alloc"), DPImpl, "")
	w.setGenerics(bxImpl, base.NoDef, false, tp("A"))
	w.md(bxImpl).typeOf = w.ty(bx, T(dynAny), T(NewParam(0, "A")))
	down := w.child(bxImpl, DPValueNs, "downcast")
	w.setGenerics(down, bxImpl, false, tp("U"))
	if got := NoTrimmedStyle.ValuePath(w, down, NewArgs(T(g2), T(Types.U8))); got != "alloc::<impl std::boxed::Bx<(dyn core::any::Any2 + 'static)>>::downcast::<u8>" {
		t.Errorf("static impl header = %q", got)
	}
	if got := NoTrimmedStyle.ValuePath(w, down, NewArgs(T(NewRef(Types.U8, Immut)), T(Types.U8))); got != "alloc::<impl std::boxed::Bx<(dyn core::any::Any2 + 'static), &u8>>::downcast::<u8>" {
		t.Errorf("impl header args stay erased = %q", got)
	}
	bxImpl2 := w.child(w.Parent(bx), DPImpl, "")
	w.setGenerics(bxImpl2, base.NoDef, false, tp("T"), tp("A"))
	w.md(bxImpl2).typeOf = w.ty(bx, T(NewParam(0, "T")), T(NewParam(1, "A")))
	bxLen := w.child(bxImpl2, DPValueNs, "len")
	w.setGenerics(bxLen, bxImpl2, false)
	for _, st := range []PrintStyle{DisplayStyle, NoTrimmedStyle} {
		if got := st.ValuePath(w, bxLen, NewArgs(T(Types.U32), T(g2))); !strings.HasSuffix(got, "Bx::<u32>::len") {
			t.Errorf("%+v: default arg after header instantiation = %q", st, got)
		}
	}
	if got := TypeName(w, NewFnDef(down, NewArgs(T(g2), T(Types.U8)))); got != "alloc::<impl alloc::boxed::Bx<dyn core::any::Any2>>::downcast<u8>" {
		t.Errorf("type_name erases impl header regions = %q", got)
	}
}
