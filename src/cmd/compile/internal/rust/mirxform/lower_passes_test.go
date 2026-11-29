package mirxform

import (
	"regexp"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// Tests of the passes of lower_intrinsics.go, lower_slice_len.go,
// ctfe_limit.go, const_eval_select.go, impossible_clauses.go,
// post_analysis_normalize.go, required_consts.go, mentioned_items.go and
// validate.go. Goldens are rustc dumps under testdata/lower (sources in
// the .rs files next to them).

// intrinsic declares intrinsic fn name with type parameters params.
func (w *world) intrinsic(name string, params []string, output string, inputs ...string) base.DefId {
	d := w.fn(name, params, output, inputs...)
	w.intrinsics[d] = &ty.IntrinsicDef{Name: name}
	return d
}

// lowerWorld declares the items of testdata/lower/*.rs.
func lowerWorld(t *testing.T, p session.PanicStrategy) *world {
	w := newWorld(t, p)
	w.setLang("Ordering", w.enumDef("Ordering", nil, tupleVariant("Less"), tupleVariant("Equal"), tupleVariant("Greater")).Did)
	w.structDef("Vec", []string{"T"}, field{"ptr", "*const T"})
	w.enumDef("E", nil, tupleVariant("A", "u8"), tupleVariant("B"), tupleVariant("C"))
	for _, n := range []string{"wrapping_add", "wrapping_sub", "wrapping_mul", "unchecked_add", "unchecked_sub",
		"unchecked_mul", "unchecked_div", "unchecked_rem"} {
		w.intrinsic(n, []string{"T"}, "T", "T", "T")
	}
	w.intrinsic("unchecked_shl", []string{"T", "U"}, "T", "T", "U")
	w.intrinsic("unchecked_shr", []string{"T", "U"}, "T", "T", "U")
	w.intrinsic("three_way_compare", []string{"T"}, "Ordering", "T", "T")
	for _, n := range []string{"add_with_overflow", "sub_with_overflow", "mul_with_overflow"} {
		w.intrinsic(n, []string{"T"}, "(T, bool)", "T", "T")
	}
	w.intrinsic("assume", nil, "()", "bool")
	w.intrinsic("forget", []string{"T"}, "()", "T")
	w.intrinsic("unreachable", nil, "!")
	w.intrinsic("ub_checks", nil, "bool")
	w.intrinsic("overflow_checks", nil, "bool")
	w.intrinsic("read_via_copy", []string{"T"}, "T", "*const T")
	w.intrinsic("discriminant_value", []string{"T"}, "isize", "&T")
	w.intrinsic("offset", []string{"P", "D"}, "P", "P", "D")
	w.intrinsic("ptr_metadata", []string{"P", "M"}, "M", "*const P")
	w.intrinsic("aggregate_raw_ptr", []string{"P", "D", "M"}, "P", "D", "M")
	w.intrinsic("transmute", []string{"T", "U"}, "U", "T")
	w.intrinsic("transmute_unchecked", []string{"T", "U"}, "U", "T")
	w.intrinsic("slice_get_unchecked", []string{"I", "S", "T"}, "I", "S", "usize")
	w.intrinsic("copy_nonoverlapping", []string{"T"}, "()", "*const T", "*mut T", "usize")
	w.intrinsic("const_eval_select", []string{"ARG", "F", "G", "RET"}, "RET", "ARG", "F", "G")
	for _, n := range []string{"arith", "cmp", "overflow", "misc", "never", "checks", "reads", "ptrs", "aggregate",
		"transmutes", "get", "copy", "slen", "slen2", "sum", "nested", "f", "g", "h", "imp", "ok", "rc", "mi", "bad"} {
		w.fn(n, nil, "()")
	}
	w.setLang("slice_len_fn", w.fn("slice_len", []string{"T"}, "usize", "&[T]"))
	w.fn("add", nil, "u32", "u32", "u32")
	w.fn("ct", nil, "u32", "u32", "bool")
	w.fn("rt", nil, "u32", "u32", "bool")
	w.fn("ct0", nil, "u32")
	w.fn("rt0", nil, "u32")
	return w
}

// lowerGolden parses testdata/lower/before in phase, validates it, runs
// passes, compares the result with testdata/lower/after and validates it
// again. rewrite, if set, is applied to both texts (for rustc syntax the
// MIR parser does not support).
func lowerGolden(t *testing.T, w *world, before, after string, phase mir.MirPhase, rewrite func(string) string, passes ...func(*middle.Ctxt, *mir.Body)) *mir.Body {
	t.Helper()
	src, want := readTestdata(t, "lower/"+before), readTestdata(t, "lower/"+after)
	if rewrite != nil {
		src, want = rewrite(src), rewrite(want)
	}
	b := w.parseMirBody(src)
	b.Phase = phase
	validateBody(w.tcx, b, "before "+before)
	for _, p := range passes {
		p(w.tcx, b)
	}
	checkBody(t, w, b, want)
	validateBody(w.tcx, b, "after "+after)
	return b
}

func TestLowerIntrinsicsGolden(t *testing.T) {
	for _, name := range []string{"arith", "cmp", "overflow", "misc", "never", "checks", "reads", "ptrs", "aggregate",
		"transmutes", "get", "copy"} {
		t.Run(name, func(t *testing.T) {
			w := lowerWorld(t, session.PanicUnwind)
			lowerGolden(t, w, "intrinsics_"+name+".before.mir", "intrinsics_"+name+".after.mir",
				mir.PhaseRuntimeInitial, nil, passLowerIntrinsics.run)
		})
	}
}

// TestLowerIntrinsicsUnhandled checks that calls of other intrinsics and
// of ordinary functions are left alone.
func TestLowerIntrinsicsUnhandled(t *testing.T) {
	w := lowerWorld(t, session.PanicUnwind)
	w.intrinsic("ctpop", []string{"T"}, "u32", "T")
	src := `fn bad(_1: u64) -> u32 {
    let mut _0: u32;
    let mut _2: u32;
    bb0: {
        _2 = ctpop::<u64>(copy _1) -> [return: bb1, unwind unreachable];
    }
    bb1: {
        _0 = add(copy _2, copy _2) -> [return: bb2, unwind continue];
    }
    bb2: {
        return;
    }
}`
	checkPasses(t, w, src, src, passLowerIntrinsics.run)
}

// sliceLenRewrite replaces rustc's `core::slice::<impl [T]>::len` paths,
// which the MIR parser cannot read, by the world's slice_len fn.
var sliceLenPath = regexp.MustCompile(`core::slice::<impl \[([^\]]+)\]>::len`)

func sliceLenRewrite(s string) string { return sliceLenPath.ReplaceAllString(s, "slice_len::<$1>") }

func TestLowerSliceLenCallsGolden(t *testing.T) {
	for _, name := range []string{"slen", "slen2"} {
		t.Run(name, func(t *testing.T) {
			w := lowerWorld(t, session.PanicUnwind)
			lowerGolden(t, w, "slice_len_"+name+".before.mir", "slice_len_"+name+".after.mir",
				mir.PhaseRuntimePostCleanup, sliceLenRewrite, passLowerSliceLenCalls.run)
		})
	}
}

// TestLowerSliceLenCallsSkips checks that compiler-introduced calls and
// worlds without the lang item are left alone.
func TestLowerSliceLenCallsSkips(t *testing.T) {
	src := sliceLenRewrite(readTestdata(t, "lower/slice_len_slen.before.mir"))
	w := lowerWorld(t, session.PanicUnwind)
	b := w.parseMirBody(src)
	b.Block(0).Term().Kind.(*mir.Call).CallSource = mir.CallMisc
	passLowerSliceLenCalls.run(w.tcx, b)
	checkBody(t, w, b, src)

	w2 := newWorld(t, session.PanicUnwind)
	w2.fn("slen", nil, "()")
	w2.fn("slice_len", []string{"T"}, "usize", "&[T]")
	checkPasses(t, w2, src, src, passLowerSliceLenCalls.run)
}

func TestCtfeLimitGolden(t *testing.T) {
	for _, name := range []string{"sum", "nested"} {
		t.Run(name, func(t *testing.T) {
			w := lowerWorld(t, session.PanicUnwind)
			lowerGolden(t, w, "ctfe_limit_"+name+".before.mir", "ctfe_limit_"+name+".after.mir",
				mir.PhaseRuntimePostCleanup, nil, passCtfeLimit.run)
		})
	}
}

// fnItemTyArg rewrites rustc's fn item types `fn(..) -> R {name}`, which
// the MIR parser cannot read, to R; const_eval_select ignores its type
// arguments.
var fnItemTyArg = regexp.MustCompile(`fn\([^)]*\) -> (\w+) \{\w+\}`)

func fnItemTyRewrite(s string) string { return fnItemTyArg.ReplaceAllString(s, "$1") }

func TestConstEvalSelectGolden(t *testing.T) {
	for _, name := range []string{"f", "g"} {
		for _, isConst := range []bool{false, true} {
			want := "const_eval_select_" + name + ".runtime.mir"
			if isConst {
				want = "const_eval_select_" + name + ".const.mir"
			}
			t.Run(want, func(t *testing.T) {
				w := lowerWorld(t, session.PanicUnwind)
				lowerGolden(t, w, "const_eval_select_"+name+".before.mir", want, mir.PhaseRuntimePostCleanup, fnItemTyRewrite,
					func(tcx *middle.Ctxt, b *mir.Body) { remapMirForConstEvalSelect(tcx, b, isConst) })
			})
		}
	}
}

// TestConstEvalSelectConstantTuple checks that a constant argument tuple
// is stored in a new temporary first.
func TestConstEvalSelectConstantTuple(t *testing.T) {
	w := lowerWorld(t, session.PanicUnwind)
	before := `fn h() -> u32 {
    let mut _0: u32;
    bb0: {
        _0 = const_eval_select::<(), u32, u32, u32>(const (), ct0, rt0) -> [return: bb1, unwind continue];
    }
    bb1: {
        return;
    }
}`
	after := `fn h() -> u32 {
    let mut _0: u32;
    let mut _1: ();
    bb0: {
        _1 = const ();
        _0 = rt0() -> [return: bb1, unwind continue];
    }
    bb1: {
        return;
    }
}`
	b := checkPasses(t, w, before, after, func(tcx *middle.Ctxt, b *mir.Body) { remapMirForConstEvalSelect(tcx, b, false) })
	if cs := b.Block(0).Term().Kind.(*mir.Call).CallSource; cs != mir.CallMisc {
		t.Errorf("call source %v, want CallMisc", cs)
	}
}

// impossibleWorld adds where clauses (fake predicates_of) and a fake
// impossible_clauses query: a clause is impossible iff it is `T: Copy`
// for a non-Copy T.
func impossibleWorld(t *testing.T) (*world, map[base.DefId][]*ty.Predicate) {
	w := lowerWorld(t, session.PanicUnwind)
	w.tupleStruct("S", nil, "u32")
	w.setLang("sized", w.trait("Sized", nil))
	copyTrait := w.trait("Copy", nil)
	w.setLang("copy", copyTrait)
	preds := map[base.DefId][]*ty.Predicate{}
	middle.PredicatesOfQuery.ProvideFor(w.tcx, func(_ *middle.Ctxt, d base.DefId) *ty.GenericPredicates {
		var sps []ty.SpannedPredicate
		for _, p := range preds[d] {
			sps = append(sps, ty.SpannedPredicate{Pred: p})
		}
		return &ty.GenericPredicates{Parent: base.NoDef, Predicates: sps}
	})
	middle.ExplicitImpliedPredicatesOfQuery.ProvideFor(w.tcx, func(*middle.Ctxt, base.DefId) []ty.SpannedPredicate { return nil })
	middle.ImpossibleClausesQuery.ProvideFor(w.tcx, func(_ *middle.Ctxt, c ty.Clauses) bool {
		for _, p := range c.Slice() {
			if tp, ok := p.AsTrait(); ok && tp.Def() == copyTrait && !w.isCopy(tp.SelfTy()) {
				return true
			}
		}
		return false
	})
	return w, preds
}

func traitPred(trait base.DefId, self *ty.Ty) *ty.Predicate {
	return ty.NewTraitRef(trait, ty.TypeArg(self)).ToPredicate()
}

func TestImpossibleClausesGolden(t *testing.T) {
	w, preds := impossibleWorld(t)
	copyTrait := w.lookup("Copy")
	preds[w.lookup("imp")] = []*ty.Predicate{traitPred(copyTrait, w.ty("S"))}
	preds[w.lookup("ok")] = []*ty.Predicate{traitPred(copyTrait, ty.Types.U32)}
	lowerGolden(t, w, "impossible_clauses_imp.before.mir", "impossible_clauses_imp.after.mir",
		mir.PhaseAnalysisInitial, nil, passImpossibleClauses.run)
	lowerGolden(t, w, "impossible_clauses_ok.before.mir", "impossible_clauses_ok.after.mir",
		mir.PhaseAnalysisInitial, nil, passImpossibleClauses.run)
}

// TestHasImpossibleClauses checks the clause filtering: structurally
// unsized `Sized` clauses are impossible even when generic, other
// generic clauses are never checked.
func TestHasImpossibleClauses(t *testing.T) {
	w, preds := impossibleWorld(t)
	copyTrait, sized := w.lookup("Copy"), w.lookup("Sized")
	tParam := ty.NewParam(0, "T")
	cases := []struct {
		preds []*ty.Predicate
		want  bool
	}{
		{nil, false},
		{[]*ty.Predicate{traitPred(copyTrait, tParam)}, false},
		{[]*ty.Predicate{traitPred(copyTrait, ty.NewTup(tParam, w.ty("S")))}, false},
		{[]*ty.Predicate{traitPred(copyTrait, w.ty("S"))}, true},
		{[]*ty.Predicate{traitPred(sized, ty.NewSlice(tParam))}, true},
		{[]*ty.Predicate{traitPred(sized, ty.NewTup(ty.Types.U8, ty.Types.Str))}, true},
		{[]*ty.Predicate{traitPred(sized, ty.NewTup(ty.Types.Str, ty.Types.U8))}, false},
		{[]*ty.Predicate{traitPred(sized, tParam)}, false},
	}
	for i, c := range cases {
		// Queries are memoized per def: give every case its own fn.
		gen := w.fn("gen"+itoa(i), []string{"T"}, "()", "T")
		preds[gen] = c.preds
		if got := hasImpossibleClauses(w.tcx, gen); got != c.want {
			t.Errorf("case %d (%v): got %v, want %v", i, c.preds, got, c.want)
		}
	}
}

// normalizeFolder is the fake normalizer of TestPostAnalysisNormalize:
// it reveals opaque type opaque as u32, normalizes projection proj to
// u64 and fails on the projection fail.
type normalizeFolder struct {
	opaque, proj, fail *ty.Ty
	failed             bool
}

func (f *normalizeFolder) FoldTy(t *ty.Ty) *ty.Ty {
	switch t {
	case f.opaque:
		return ty.Types.U32
	case f.proj:
		return ty.Types.U64
	case f.fail:
		f.failed = true
		return t
	}
	return ty.SuperFoldTy(f, t)
}

func (f *normalizeFolder) FoldConst(c *ty.Const) *ty.Const { return ty.SuperFoldConst(f, c) }

func TestPostAnalysisNormalize(t *testing.T) {
	w := lowerWorld(t, session.PanicUnwind)
	tr := w.trait("Tr", nil)
	assoc := w.def(tr, ty.DPTypeNs, "A", base.DefAssocTy)
	failAssoc := w.def(tr, ty.DPTypeNs, "F", base.DefAssocTy)
	opqDef := w.def(w.root, ty.DPTypeNs, "Opq", base.DefOpaqueTy)
	opq := ty.NewOpaque(opqDef, ty.GenericArgs{})
	proj := ty.NewProjection(assoc, ty.NewArgsFromTys(ty.Types.I32))
	failTy := ty.NewProjection(failAssoc, ty.NewArgsFromTys(ty.Types.I32))
	middle.TryNormalizeGenericArgAfterErasingRegionsQuery.ProvideFor(w.tcx, func(_ *middle.Ctxt, in middle.ArgInput) middle.NormalizeResult {
		if in.Env.Mode != ty.PostAnalysis {
			t.Errorf("normalizing in %v, want post-analysis", in.Env.Mode)
		}
		f := &normalizeFolder{opaque: opq, proj: proj, fail: failTy}
		r := in.Arg.FoldWith(f)
		return middle.NormalizeResult{Arg: r, OK: !f.failed}
	})
	idFn := w.fn("id", []string{"T"}, "T", "T")
	opt := w.adts[w.lookup("Option")]
	tup := ty.NewTup(opq, ty.Types.U8)
	decls := []mir.LocalDecl{
		mir.NewLocalDecl(ty.Types.U64, base.Span{}),
		mir.NewLocalDecl(opq, base.Span{}),
		mir.NewLocalDecl(proj, base.Span{}),
		mir.NewLocalDecl(ty.NewImmRef(opq), base.Span{}),
		mir.NewLocalDecl(tup, base.Span{}),
		mir.NewLocalDecl(failTy, base.Span{}),
		mir.NewLocalDecl(ty.NewAdt(opt, ty.NewArgsFromTys(opq)), base.Span{}),
		mir.NewLocalDecl(opq, base.Span{}),
	}
	si := mir.OutermostSourceInfo(base.Span{})
	// _1 = copy ((_4 as (u32, u8)).0: Opq)
	castField := mir.NewPlace(4, mir.OpaqueCastElem(ty.NewTup(ty.Types.U32, ty.Types.U8)), mir.FieldElem(0, opq))
	idOp := mir.ConstantOf(&mir.ConstOperand{Const: mir.ZeroSizedConst(ty.NewFnDef(idFn, ty.NewArgsFromTys(opq)))})
	blocks := []mir.BasicBlockData{{
		Statements: []mir.Statement{
			mir.NewAssign(si, mir.PlaceFromLocal(1), &mir.Use{Operand: mir.CopyOf(castField)}),
			mir.NewAssign(si, mir.PlaceFromLocal(0), &mir.Cast{Kind: mir.SimpleCast(mir.CastIntToInt), Operand: mir.CopyOf(mir.PlaceFromLocal(2)), Ty: proj}),
			mir.NewAssign(si, mir.PlaceFromLocal(6), &mir.Aggregate{
				Kind:     &mir.AggregateKind{Kind: mir.AggAdt, Def: opt.Did, Variant: 1, Args: ty.NewArgsFromTys(opq), ActiveField: mir.NoField},
				Operands: []mir.Operand{mir.CopyOf(mir.PlaceFromLocal(1))}}),
		},
		Terminator: &mir.Terminator{SourceInfo: si, Kind: &mir.Call{Func: idOp, Args: []mir.Spanned[mir.Operand]{{Node: mir.MoveOf(mir.PlaceFromLocal(1))}},
			Destination: mir.PlaceFromLocal(7), Target: 1, Unwind: mir.UnwindActionContinue, CallSource: mir.CallNormal}},
	}, {Terminator: &mir.Terminator{SourceInfo: si, Kind: &mir.Return{}}}}
	b := mir.NewBody(mir.ItemSource(w.lookup("bad")), blocks, []mir.SourceScopeData{{ParentScope: mir.NoSourceScope, InlinedParentScope: mir.NoSourceScope}}, decls, 0, nil, base.Span{}, nil)
	b.Phase = mir.PhaseAnalysisPostCleanup

	passPostAnalysisNormalize.run(w.tcx, b)

	wantDecls := []*ty.Ty{ty.Types.U64, ty.Types.U32, ty.Types.U64, ty.NewImmRef(ty.Types.U32), ty.NewTup(ty.Types.U32, ty.Types.U8),
		failTy, ty.NewAdt(opt, ty.NewArgsFromTys(ty.Types.U32)), ty.Types.U32}
	for i, d := range b.LocalDecls {
		if d.Ty != wantDecls[i] {
			t.Errorf("_%d: type %v, want %v", i, d.Ty, wantDecls[i])
		}
	}
	stmts := b.Block(0).Statements
	if got, want := stmts[0].Rvalue.(*mir.Use).Operand.Place, mir.NewPlace(4, mir.FieldElem(0, ty.Types.U32)); got != want {
		t.Errorf("opaque cast place: got %v, want %v", got.Projection.Slice(), want.Projection.Slice())
	}
	if got := stmts[1].Rvalue.(*mir.Cast).Ty; got != ty.Types.U64 {
		t.Errorf("cast type %v, want u64", got)
	}
	if got := stmts[2].Rvalue.(*mir.Aggregate).Kind.Args; got != ty.NewArgsFromTys(ty.Types.U32) {
		t.Errorf("aggregate args %v, want [u32]", got)
	}
	call := b.Block(0).Term().Kind.(*mir.Call)
	if got, want := call.Func.Const.Ty(), ty.NewFnDef(idFn, ty.NewArgsFromTys(ty.Types.U32)); got != want {
		t.Errorf("callee type %v, want %v", got, want)
	}
	b.Phase = mir.PhaseRuntimeInitial
	validateBody(w.tcx, b, "after PostAnalysisNormalize")
}

func TestRequiredConsts(t *testing.T) {
	w := lowerWorld(t, session.PanicUnwind)
	a, bc := w.constItem("A", "i32"), w.constItem("B", "i32")
	w.constItem("C", "i32")
	b := w.parseMirBody(`fn rc(_1: bool) -> i32 {
    let mut _0: i32;
    let mut _2: i32;
    bb0: {
        switchInt(copy _1) -> [0: bb2, otherwise: bb1];
    }
    bb1: {
        _2 = const A;
        _0 = Add(copy _2, const 1_i32);
        goto -> bb3;
    }
    bb2: {
        _0 = const B;
        goto -> bb3;
    }
    bb3: {
        return;
    }
    bb4: {
        _0 = const C;
        goto -> bb3;
    }
}`)
	computeRequiredConsts(b)
	// Reverse postorder visits bb0, bb2, bb1, bb3; bb4 is unreachable and
	// evaluated values are not required.
	var got []base.DefId
	for _, rc := range b.RequiredConsts {
		got = append(got, rc.Const.Uneval.Def)
	}
	if len(got) != 2 || got[0] != bc || got[1] != a {
		t.Errorf("required consts %v, want [B A]", got)
	}
}

func TestMentionedItems(t *testing.T) {
	w := lowerWorld(t, session.PanicUnwind)
	w.tupleStruct("S", nil, "i32")
	w.dropImpl("S")
	w.structDef("W", []string{"T"}, field{"v", "T"})
	foo := w.fn("foo", nil, "i32", "i32")
	b := w.parseMirBody(`fn mi(_1: S, _2: &W<[i32; 2]>, _3: &[i32; 2]) -> () {
    let mut _0: ();
    let mut _4: &W<[i32]>;
    let mut _5: &[i32];
    let mut _6: fn(i32) -> i32;
    let mut _7: i32;
    bb0: {
        _4 = copy _2 as &W<[i32]> (PointerCoercion(Unsize, Implicit));
        _5 = copy _3 as &[i32] (PointerCoercion(Unsize, Implicit));
        _6 = foo as fn(i32) -> i32 (PointerCoercion(ReifyFnPointer(Safe), AsCast));
        _7 = foo(const 1_i32) -> [return: bb1, unwind: bb3];
    }
    bb1: {
        drop(_1) -> [return: bb2, unwind: bb4];
    }
    bb2: {
        return;
    }
    bb3 (cleanup): {
        drop(_1) -> [return: bb4, unwind terminate(cleanup)];
    }
    bb4 (cleanup): {
        resume;
    }
}`)
	passMentionedItems.run(w.tcx, b)
	fooTy := w.tcx.TypeOf(foo)
	sTy := w.ty("S")
	want := []mir.MentionedItem{
		{Kind: mir.MentionedUnsizeCast, Ty: w.ty("&W<[i32; 2]>"), Target: w.ty("&W<[i32]>")},
		{Kind: mir.MentionedFn, Ty: fooTy},
		{Kind: mir.MentionedFn, Ty: fooTy},
		{Kind: mir.MentionedDrop, Ty: sTy},
		{Kind: mir.MentionedDrop, Ty: sTy},
	}
	if len(b.MentionedItems) != len(want) {
		t.Fatalf("got %d mentioned items %v, want %d", len(b.MentionedItems), b.MentionedItems, len(want))
	}
	for i, m := range b.MentionedItems {
		if m.Node != want[i] {
			t.Errorf("item %d: got %+v, want %+v", i, m.Node, want[i])
		}
	}
}

// lowerExpectBug runs f and checks that it reports a compiler bug whose
// message contains want.
func lowerExpectBug(t *testing.T, want string, f func()) {
	t.Helper()
	defer func() {
		t.Helper()
		r := recover()
		ice, ok := r.(*base.ICE)
		if !ok {
			t.Errorf("expected a bug containing %q, got %v", want, r)
			return
		}
		if ice.Unsupported || !strings.Contains(ice.Msg, want) {
			t.Errorf("expected a bug containing %q, got %q", want, ice.Msg)
		}
	}()
	f()
}

// TestValidateRejects checks that the validator rejects malformed bodies
// with a precise message.
func TestValidateRejects(t *testing.T) {
	cases := []struct {
		name  string
		phase mir.MirPhase
		panic session.PanicStrategy
		want  string
		src   string
	}{
		{"invalid block", mir.PhaseRuntimeInitial, session.PanicUnwind, "encountered jump to invalid basic block bb7", `
    let mut _0: ();
    bb0: { goto -> bb7; }`},
		{"start predecessor", mir.PhaseRuntimeInitial, session.PanicUnwind, "start block must not have predecessors", `
    let mut _0: ();
    bb0: { goto -> bb0; }`},
		{"normal edge into cleanup", mir.PhaseRuntimeInitial, session.PanicUnwind, "Normal edge to bb1 violates unwind invariants (cleanup false -> true)", `
    let mut _0: ();
    bb0: { goto -> bb1; }
    bb1 (cleanup): { resume; }`},
		{"return from cleanup", mir.PhaseRuntimeInitial, session.PanicUnwind, "Cannot `Return` from cleanup basic block", `
    let mut _0: ();
    bb0: { _0 = f(const true) -> [return: bb2, unwind: bb1]; }
    bb1 (cleanup): { return; }
    bb2: { return; }`},
		{"resume outside cleanup", mir.PhaseRuntimeInitial, session.PanicUnwind, "Cannot `UnwindResume` from non-cleanup basic block", `
    let mut _0: ();
    bb0: { resume; }`},
		{"continue in no-unwind fn", mir.PhaseRuntimePostCleanup, session.PanicAbort, "`UnwindAction::Continue` in no-unwind function", `
    let mut _0: ();
    bb0: { _0 = f(const true) -> [return: bb1, unwind continue]; }
    bb1: { return; }`},
		{"undeclared local", mir.PhaseRuntimeInitial, session.PanicUnwind, "local _5 has no corresponding declaration", `
    let mut _0: ();
    let mut _1: i32;
    bb0: { _1 = copy _5; return; }`},
		{"set discriminant too early", mir.PhaseAnalysisPostCleanup, session.PanicUnwind, "`SetDiscriminant`is not allowed until deaggregation", `
    let mut _0: ();
    let mut _1: E;
    bb0: { discriminant(_1) = 1; return; }`},
		{"duplicated switch values", mir.PhaseRuntimeInitial, session.PanicUnwind, "duplicated values in `SwitchInt` terminator", `
    let mut _0: ();
    let mut _1: u8;
    bb0: { switchInt(copy _1) -> [1: bb1, 1: bb1, otherwise: bb1]; }
    bb1: { return; }`},
		{"bad switch value", mir.PhaseRuntimeInitial, session.PanicUnwind, "is not a proper bool", `
    let mut _0: ();
    let mut _1: bool;
    bb0: { switchInt(copy _1) -> [2: bb1, otherwise: bb1]; }
    bb1: { return; }`},
		{"assignment type", mir.PhaseRuntimeInitial, session.PanicUnwind, "incompatible types", `
    let mut _0: ();
    let mut _1: u8;
    let mut _2: i32;
    bb0: { _2 = copy _1; return; }`},
		{"field type", mir.PhaseRuntimeInitial, session.PanicUnwind, "specified type `u8`, but actual type is `i32`", `
    let mut _0: ();
    let mut _1: (i32,);
    let mut _2: u8;
    bb0: { _2 = copy (_1.0: u8); return; }`},
		{"later deref", mir.PhaseRuntimeInitial, session.PanicUnwind, "has deref as a later projection", `
    let mut _0: ();
    let mut _1: &(&i32,);
    let mut _2: i32;
    bb0: { _2 = copy (*((*_1).0: &i32)); return; }`},
		{"compare refs", mir.PhaseRuntimeInitial, session.PanicUnwind, "Cannot Lt compare type", `
    let mut _0: ();
    let mut _1: &i32;
    let mut _2: bool;
    bb0: { _2 = Lt(copy _1, copy _1); return; }`},
		{"index type", mir.PhaseRuntimeInitial, session.PanicUnwind, "bad index (u8 != usize)", `
    let mut _0: ();
    let mut _1: [i32; 2];
    let mut _2: u8;
    let mut _3: i32;
    bb0: { _3 = copy _1[_2]; return; }`},
		{"assert condition", mir.PhaseRuntimeInitial, session.PanicUnwind, "non-boolean condition of type u8", `
    let mut _0: ();
    let mut _1: u8;
    bb0: { assert(copy _1, "index out of bounds: the length is {} but the index is {}", copy _1, copy _1) -> [success: bb1, unwind continue]; }
    bb1: { return; }`},
		{"non-callable", mir.PhaseRuntimeInitial, session.PanicUnwind, "encountered non-callable type u8 in `Call` terminator", `
    let mut _0: ();
    let mut _1: u8;
    bb0: { _0 = copy _1(const true) -> [return: bb1, unwind continue]; }
    bb1: { return; }`},
		{"assume type", mir.PhaseRuntimeInitial, session.PanicUnwind, "`assume` argument must be `bool`, but got: `u8`", `
    let mut _0: ();
    let mut _1: u8;
    bb0: { assume(copy _1); return; }`},
		{"cleanup control flow", mir.PhaseRuntimeInitial, session.PanicUnwind, "Cleanup control flow violation: The blocks dominated by bb4 have edges to both", `
    let mut _0: ();
    bb0: { _0 = f(const true) -> [return: bb1, unwind: bb4]; }
    bb1: { _0 = f(const true) -> [return: bb2, unwind: bb5]; }
    bb2: { _0 = f(const true) -> [return: bb3, unwind: bb6]; }
    bb3: { return; }
    bb4 (cleanup): { switchInt(const 0_u8) -> [0: bb5, otherwise: bb6]; }
    bb5 (cleanup): { resume; }
    bb6 (cleanup): { resume; }`},
		{"raw ptr aggregate before runtime", mir.PhaseAnalysisPostCleanup, session.PanicUnwind, "RawPtr should be in runtime MIR only", `
    let mut _0: ();
    let mut _1: *const u8;
    let mut _2: *const u8;
    bb0: { _2 = *const u8 from (copy _1, const ()); return; }`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := lowerWorld(t, c.panic)
			w.fn("f", nil, "()", "bool")
			b := w.parseMirBody("fn bad() -> () {" + c.src + "\n}")
			b.Phase = c.phase
			lowerExpectBug(t, c.want, func() { validateBody(w.tcx, b, "test") })
		})
	}
}

// TestValidateAccepts checks bodies the rejection cases are variations of.
func TestValidateAccepts(t *testing.T) {
	w := lowerWorld(t, session.PanicUnwind)
	w.fn("f", nil, "()", "bool")
	for _, src := range []string{`
    let mut _0: ();
    bb0: { _0 = f(const true) -> [return: bb1, unwind: bb2]; }
    bb1: { return; }
    bb2 (cleanup): { resume; }`, `
    let mut _0: ();
    let mut _1: &(&i32,);
    let mut _2: &i32;
    let mut _3: i32;
    let mut _4: [i32; 2];
    let mut _5: usize;
    bb0: { _2 = copy ((*_1).0: &i32); _3 = copy (*_2); _3 = copy _4[_5]; _3 = copy _4[1 of 2]; return; }`} {
		b := w.parseMirBody("fn bad() -> () {" + src + "\n}")
		b.Phase = mir.PhaseRuntimePostCleanup
		validateBody(w.tcx, b, "test")
	}
}
