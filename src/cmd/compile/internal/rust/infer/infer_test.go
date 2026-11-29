package infer

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

func TestUnifyEveryKind(t *testing.T) {
	e := newTestEnv(t)
	tys := ty.Types
	dyn := func(item *ty.Ty) *ty.Ty {
		return ty.NewDynamic(ty.NewExistentialPredicates(
			ty.ExTraitPred(ty.ExistentialTraitRef{Def: e.tr}),
			ty.ExProjectionPred(ty.ExistentialProjection{Def: e.item, Term: ty.TypeTerm(item)}),
		))
	}
	sig := func(a, r *ty.Ty) *ty.Ty {
		return ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{a}, r, false, ty.Safe, ty.AbiRust))
	}
	// Each case builds the pattern (with variables) and the concrete type
	// from the same leaves.
	cases := []struct {
		name string
		mk   func(a, b *ty.Ty) *ty.Ty
	}{
		{"adt", func(a, b *ty.Ty) *ty.Ty { return e.pairOf(a, e.vecOf(b)) }},
		{"nested", func(a, b *ty.Ty) *ty.Ty { return e.vecOf(e.vecOf(e.pairOf(e.vecOf(a), b))) }},
		{"ref", func(a, b *ty.Ty) *ty.Ty { return ty.NewTup(ty.NewImmRef(a), ty.NewMutRef(b)) }},
		{"ptr", func(a, b *ty.Ty) *ty.Ty { return ty.NewTup(ty.NewImmPtr(a), ty.NewMutPtr(b)) }},
		{"array", func(a, b *ty.Ty) *ty.Ty { return ty.NewArrayUsize(e.pairOf(a, b), 4) }},
		{"slice", func(a, b *ty.Ty) *ty.Ty { return ty.NewSlice(ty.NewTup(a, b)) }},
		{"tuple", func(a, b *ty.Ty) *ty.Ty { return ty.NewTup(a, tys.Bool, b, tys.Char) }},
		{"fnptr", func(a, b *ty.Ty) *ty.Ty { return sig(a, b) }},
		{"fndef", func(a, b *ty.Ty) *ty.Ty {
			return ty.NewFnDef(e.foo, ty.NewArgs(ty.TypeArg(e.pairOf(a, b)), ty.ConstArg(usize(3))))
		}},
		{"dyn", func(a, b *ty.Ty) *ty.Ty { return ty.NewImmRef(dyn(e.pairOf(a, b))) }},
		{"closure", func(a, b *ty.Ty) *ty.Ty { return ty.NewClosure(e.closure, ty.NewArgsFromTys(a, b, tys.I8)) }},
		{"projection", func(a, b *ty.Ty) *ty.Ty { return e.proj(e.pairOf(a, b)) }},
		{"opaque-same", func(a, b *ty.Ty) *ty.Ty { return ty.NewTup(e.opaque(a), b) }},
		{"param", func(a, b *ty.Ty) *ty.Ty { return ty.NewTup(ty.NewParam(0, "T"), a, b) }},
		{"leaves", func(a, b *ty.Ty) *ty.Ty {
			return ty.NewTup(a, b, tys.Never, tys.Str, tys.Unit, ty.NewForeign(e.foreign), tys.F64, tys.U128)
		}},
		{"pat", func(a, b *ty.Ty) *ty.Ty {
			return ty.NewTup(ty.NewPat(tys.U32, ty.NewRangePattern(ty.NewIntConst(tys.U32, base.U128From64(1)), ty.NewIntConst(tys.U32, base.U128From64(9)))), a, b)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			infcx := e.infcx()
			x, y := infcx.NextTyVar(base.Span{}), infcx.NextTyVar(base.Span{})
			concrete := c.mk(tys.I32, e.vecOf(tys.U8))
			pattern := c.mk(x, y)
			if obls := mustEq(t, infcx, pattern, concrete); len(obls) != 0 {
				t.Fatalf("unexpected obligations %v", obls)
			}
			if got := resolved(t, infcx, pattern); got != concrete {
				t.Fatalf("resolved %v, want %v", got, concrete)
			}
			if got := infcx.ShallowResolve(x); got != tys.I32 {
				t.Fatalf("x = %v", got)
			}
			// The other direction, on a fresh context.
			infcx = e.infcx()
			x, y = infcx.NextTyVar(base.Span{}), infcx.NextTyVar(base.Span{})
			pattern = c.mk(x, y)
			mustEq(t, infcx, concrete, pattern)
			if got := resolved(t, infcx, pattern); got != concrete {
				t.Fatalf("resolved %v, want %v", got, concrete)
			}
		})
	}
}

func TestMismatches(t *testing.T) {
	e := newTestEnv(t)
	tys := ty.Types
	infcx := e.infcx()
	mustFail(t, infcx, tys.I32, tys.U32, ErrSorts)
	mustFail(t, infcx, e.vecOf(tys.I32), e.pairOf(tys.I32, tys.I32), ErrSorts)
	mustFail(t, infcx, ty.NewTup(tys.I32), ty.NewTup(tys.I32, tys.I32), ErrTupleSize)
	mustFail(t, infcx, ty.NewImmRef(tys.I32), ty.NewMutRef(tys.I32), ErrMutability)
	mustFail(t, infcx, ty.NewArrayUsize(tys.I32, 3), ty.NewArrayUsize(tys.I32, 4), ErrArraySize)
	f1 := ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{tys.I32}, tys.Unit, false, ty.Safe, ty.AbiRust))
	f2 := ty.NewFnPtr(ty.NewFnSig(nil, tys.Unit, false, ty.Safe, ty.AbiRust))
	f3 := ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{tys.U8}, tys.Unit, false, ty.Safe, ty.AbiRust))
	f4 := ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{tys.I32}, tys.Unit, false, ty.Unsafe, ty.AbiRust))
	mustFail(t, infcx, f1, f2, ErrArgCount)
	mustFail(t, infcx, f1, f4, ErrSafetyMismatch)
	_, err := at(infcx).Eq(DefineOpaqueTypesYes, f1, f3)
	if te, ok := err.(*TypeError); !ok || te.Kind != ErrArgumentSorts || te.Index != 0 {
		t.Fatalf("fn arg mismatch: %v", err)
	}
	if _, err := at(infcx).EqTraitRefs(DefineOpaqueTypesYes, ty.NewTraitRef(e.tr, ty.TypeArg(tys.I32)), ty.NewTraitRef(e.tr, ty.TypeArg(tys.U8))); err == nil {
		t.Fatal("trait refs")
	}
	// A failed unification inside CommitIfOk leaves no partial binding.
	x := infcx.NextTyVar(base.Span{})
	err = infcx.CommitIfOk(func(Snapshot) error {
		_, err := at(infcx).Eq(DefineOpaqueTypesYes, ty.NewTup(x, tys.I32), ty.NewTup(tys.U8, tys.U8))
		return err
	})
	if err == nil || infcx.ShallowResolve(x) != x {
		t.Fatalf("partial binding survived: %v %v", err, infcx.ShallowResolve(x))
	}
	// Error types relate to anything.
	mustEq(t, infcx, tys.Error, e.vecOf(tys.I32))
}

func TestIntFloatVars(t *testing.T) {
	e := newTestEnv(t)
	tys := ty.Types
	infcx := e.infcx()
	i := infcx.NextIntVar()
	mustEq(t, infcx, i, tys.U8)
	if infcx.ShallowResolve(i) != tys.U8 {
		t.Fatal("?int != u8")
	}
	j := infcx.NextIntVar()
	mustFail(t, infcx, j, tys.F32, ErrSorts)
	mustFail(t, infcx, j, tys.Bool, ErrSorts)
	f := infcx.NextFloatVar(base.Span{})
	mustFail(t, infcx, f, tys.I32, ErrSorts)
	mustFail(t, infcx, f, j, ErrSorts)
	k := infcx.NextIntVar()
	mustEq(t, infcx, j, k)
	mustEq(t, infcx, tys.I64, k)
	if infcx.ShallowResolve(j) != tys.I64 {
		t.Fatal("unified int vars")
	}
	g := infcx.NextFloatVar(base.Span{})
	mustEq(t, infcx, f, g)
	mustEq(t, infcx, g, tys.F64)
	if infcx.ShallowResolve(f) != tys.F64 {
		t.Fatal("float var")
	}
	// A type variable unified with an int variable resolves through it.
	x := infcx.NextTyVar(base.Span{})
	m := infcx.NextIntVar()
	mustEq(t, infcx, x, m)
	if r := infcx.ShallowResolve(x); r.Kind() != ty.Infer || r.InferTy().Kind != ty.IntVar {
		t.Fatalf("x = %v", r)
	}
	mustFail(t, infcx, x, tys.F32, ErrSorts)
	mustEq(t, infcx, x, tys.Usize)
	if infcx.ShallowResolve(m) != tys.Usize {
		t.Fatal("int var through type var")
	}
	_, ints, floats := infcx.UnresolvedRootVariables()
	if len(ints) != 0 || len(floats) != 0 {
		t.Fatalf("unresolved %v %v", ints, floats)
	}
	n := infcx.NextIntVar()
	if got := ResolveNumericLiteralsWithDefault(infcx, ty.NewTup(n, infcx.NextFloatVar(base.Span{}))); got != ty.NewTup(tys.I32, tys.F64) {
		t.Fatalf("defaults %v", got)
	}
}

func TestOccursCheck(t *testing.T) {
	e := newTestEnv(t)
	infcx := e.infcx()
	x := infcx.NextTyVar(base.Span{})
	mustFail(t, infcx, x, e.vecOf(x), ErrCyclicTy)
	y := infcx.NextTyVar(base.Span{})
	mustEq(t, infcx, x, y)
	mustFail(t, infcx, x, e.pairOf(ty.Types.I32, ty.NewImmRef(y)), ErrCyclicTy)
	// Sub-relations generalize; the cycle is still detected.
	if _, err := infcx.SubRaw(DummyCause(), ty.EmptyParamEnv, DefineOpaqueTypesYes, y, ty.NewSlice(x)); err == nil {
		t.Fatal("cycle through sub")
	}
	// Through a known variable.
	z := infcx.NextTyVar(base.Span{})
	mustEq(t, infcx, z, ty.NewTup(x))
	mustFail(t, infcx, y, e.vecOf(z), ErrCyclicTy)
	// Consts.
	c := infcx.NextConstVar(base.Span{})
	u := ty.NewUnevaluatedConst(ty.UnevaluatedConst{Def: e.anon, Args: ty.NewArgs(ty.ConstArg(c))})
	if _, err := at(infcx).EqConst(DefineOpaqueTypesYes, c, u); err == nil {
		t.Fatal("cyclic const")
	} else if te := err.(*TypeError); te.Kind != ErrCyclicConst {
		t.Fatalf("cyclic const: %v", err)
	}
}

func TestGeneralizationWithAliases(t *testing.T) {
	e := newTestEnv(t)
	infcx := e.infcx()
	x := infcx.NextTyVar(base.Span{})
	// <?x as Tr>::Item == ?x: delayed through a projection obligation.
	obls := mustEq(t, infcx, e.proj(x), x)
	if len(obls) != 1 || obls[0].Predicate.Kind() != ty.PredProjection {
		t.Fatalf("obligations %v", obls)
	}
	p := obls[0].Predicate.Projection()
	if p.Alias.Args.TypeAt(0) != x || p.Term.Ty() == nil || p.Term.Ty().Kind() != ty.Infer {
		t.Fatalf("projection %v", obls[0].Predicate)
	}
	if r, ok := infcx.RootVid(x); !ok || tyVarTy(uint32(r)) != infcx.ShallowResolve(p.Term.Ty()) {
		t.Fatalf("x not unified with the fresh variable")
	}

	// ?y == Vec<<?y as Tr>::Item>: the alias is replaced by a fresh variable.
	y := infcx.NextTyVar(base.Span{})
	obls = mustEq(t, infcx, y, e.vecOf(e.proj(y)))
	ry := infcx.ShallowResolve(y)
	if ry.Kind() != ty.Adt || ry.Args().TypeAt(0).Kind() != ty.Infer {
		t.Fatalf("y = %v", ry)
	}
	if len(obls) != 1 || obls[0].Predicate.Kind() != ty.PredProjection {
		t.Fatalf("obligations %v", obls)
	}

	// Aliases without the variable are kept as they are.
	z := infcx.NextTyVar(base.Span{})
	mustEq(t, infcx, z, e.vecOf(e.proj(ty.Types.I32)))
	if infcx.ShallowResolve(z) != e.vecOf(e.proj(ty.Types.I32)) {
		t.Fatal("alias generalization")
	}
	// An inherent/opaque alias containing the variable is a cycle.
	w := infcx.NextTyVar(base.Span{})
	mustFail(t, infcx, w, ty.NewOpaque(e.other, ty.NewArgsFromTys(w)), ErrCyclicTy)
}

func TestSubtypingVariables(t *testing.T) {
	e := newTestEnv(t)
	infcx := e.infcx()
	a, b := infcx.NextTyVar(base.Span{}), infcx.NextTyVar(base.Span{})
	obls, err := infcx.SubRaw(DummyCause(), ty.EmptyParamEnv, DefineOpaqueTypesYes, ty.NewImmRef(a), ty.NewImmRef(b))
	if err != nil || len(obls) != 1 || obls[0].Predicate.Kind() != ty.PredSubtype {
		t.Fatalf("sub of vars: %v %v", obls, err)
	}
	if infcx.ShallowResolve(a) == infcx.ShallowResolve(b) {
		t.Fatal("subtyping must not equate")
	}
	// The predicate stalls while both sides are variables and sub-unifies.
	_, _, stalled := infcx.SubtypePredicate(obls[0].Cause, obls[0].ParamEnv, obls[0].Predicate)
	if !stalled || infcx.SubUnificationTableRootVar(TyVid(a.InferTy().Index)) != infcx.SubUnificationTableRootVar(TyVid(b.InferTy().Index)) {
		t.Fatal("stalled subtype predicate")
	}
	// Invariant positions equate.
	c, d := infcx.NextTyVar(base.Span{}), infcx.NextTyVar(base.Span{})
	obls, err = infcx.SubRaw(DummyCause(), ty.EmptyParamEnv, DefineOpaqueTypesYes, ty.NewMutRef(c), ty.NewMutRef(d))
	if err != nil || len(obls) != 0 || infcx.RootVar(TyVid(c.InferTy().Index)) != infcx.RootVar(TyVid(d.InferTy().Index)) {
		t.Fatalf("&mut sub: %v %v", obls, err)
	}
	// Generalization: ?x <: &?y instantiates ?x with &?z and relates ?z <: ?y.
	x, y := infcx.NextTyVar(base.Span{}), infcx.NextTyVar(base.Span{})
	obls, err = infcx.SubRaw(DummyCause(), ty.EmptyParamEnv, DefineOpaqueTypesYes, x, ty.NewImmRef(y))
	if err != nil || len(obls) != 1 {
		t.Fatalf("generalized sub: %v %v", obls, err)
	}
	rx := infcx.ShallowResolve(x)
	if rx.Kind() != ty.Ref || rx.Elem() == y {
		t.Fatalf("x = %v", rx)
	}
	// LUB of a variable and a type is a fresh variable bounded by both.
	v := infcx.NextTyVar(base.Span{})
	ok, err := at(infcx).Lub(v, ty.Types.I32)
	if err != nil || ok.Value.Kind() != ty.Infer || infcx.ShallowResolve(ok.Value) != ty.Types.I32 || infcx.ShallowResolve(v) != ty.Types.I32 {
		t.Fatalf("lub: %+v %v", ok, err)
	}
	// LUB of two variables relates both to a fresh one by subtyping.
	v1, v2 := infcx.NextTyVar(base.Span{}), infcx.NextTyVar(base.Span{})
	ok, err = at(infcx).Lub(v1, v2)
	if err != nil || len(ok.Obligations) != 2 || ok.Obligations[0].Predicate.Kind() != ty.PredSubtype {
		t.Fatalf("lub of vars: %+v %v", ok, err)
	}
	ok, err = at(infcx).Lub(e.vecOf(ty.Types.I32), e.vecOf(ty.Types.I32))
	if err != nil || ok.Value != e.vecOf(ty.Types.I32) {
		t.Fatalf("lub identical: %v", err)
	}
	if _, err := at(infcx).Lub(ty.Types.I32, ty.Types.U32); err == nil {
		t.Fatal("lub mismatch")
	}
}

func TestConstUnification(t *testing.T) {
	e := newTestEnv(t)
	infcx := e.infcx()
	c := infcx.NextConstVar(base.Span{})
	arr := ty.NewArray(ty.Types.U8, c)
	mustEq(t, infcx, arr, ty.NewArrayUsize(ty.Types.U8, 3))
	if infcx.ShallowResolveConst(c) != usize(3) {
		t.Fatal("const var")
	}
	d, f := infcx.NextConstVar(base.Span{}), infcx.NextConstVar(base.Span{})
	if _, err := at(infcx).EqConst(DefineOpaqueTypesYes, d, f); err != nil {
		t.Fatal(err)
	}
	if infcx.RootConstVar(ConstVid(d.InferConst().Index)) != infcx.RootConstVar(ConstVid(f.InferConst().Index)) {
		t.Fatal("const vars not unified")
	}
	mustEq(t, infcx, ty.NewArray(ty.Types.U8, f), ty.NewArrayUsize(ty.Types.U8, 7))
	if infcx.ShallowResolveConst(d) != usize(7) {
		t.Fatal("const var through union")
	}
	if _, err := at(infcx).EqConst(DefineOpaqueTypesYes, d, usize(8)); err == nil {
		t.Fatal("const mismatch")
	}
	// Const params, unevaluated consts and value trees.
	p := ty.NewParamConst(1, "N")
	if _, err := at(infcx).EqConst(DefineOpaqueTypesYes, p, ty.NewParamConst(1, "N")); err != nil {
		t.Fatal(err)
	}
	g := infcx.NextConstVar(base.Span{})
	u1 := ty.NewUnevaluatedConst(ty.UnevaluatedConst{Def: e.anon, Args: ty.NewArgs(ty.ConstArg(g))})
	u2 := ty.NewUnevaluatedConst(ty.UnevaluatedConst{Def: e.anon, Args: ty.NewArgs(ty.ConstArg(usize(1)))})
	if _, err := at(infcx).EqConst(DefineOpaqueTypesYes, u1, u2); err != nil || infcx.ShallowResolveConst(g) != usize(1) {
		t.Fatalf("unevaluated: %v", err)
	}
	b1 := ty.NewValueConst(ty.Types.Unit, ty.BranchValTree(usize(1), usize(2)))
	b2 := ty.NewValueConst(ty.Types.Unit, ty.BranchValTree(usize(1), usize(3)))
	if _, err := at(infcx).EqConst(DefineOpaqueTypesYes, b1, b2); err == nil {
		t.Fatal("valtree mismatch")
	}
	// fresh_args_for_item creates a type and a const variable.
	args := infcx.FreshArgsForItem(base.Span{}, e.foo)
	if args.Len() != 2 || args.At(0).Ty().Kind() != ty.Infer || args.At(1).Const().Kind() != ty.ConstInfer {
		t.Fatalf("fresh args %v", args)
	}
	if o := infcx.TypeVarOrigin(TyVid(args.At(0).Ty().InferTy().Index)); o.ParamDefId != e.generics[e.foo].OwnParams[0].Def {
		t.Fatalf("origin %v", o)
	}
	if o, ok := infcx.ConstVarOrigin(ConstVid(args.At(1).Const().InferConst().Index)); !ok || o.ParamDefId != e.generics[e.foo].OwnParams[1].Def {
		t.Fatalf("const origin %v", o)
	}
}

func TestFullyResolve(t *testing.T) {
	e := newTestEnv(t)
	infcx := e.infcx()
	x := infcx.NextTyVar(base.Span{})
	i := infcx.NextIntVar()
	c := infcx.NextConstVar(base.Span{})
	check := func(v *ty.Ty, kind TyOrConstInferVarKind) {
		t.Helper()
		_, err := FullyResolve(infcx, v)
		fe, ok := err.(*FixupError)
		if !ok || fe.Unresolved.Kind != kind {
			t.Fatalf("FullyResolve(%v) = %v", v, err)
		}
	}
	check(e.vecOf(x), InferVarTy)
	check(ty.NewTup(ty.Types.I32, i), InferVarInt)
	check(ty.NewArray(ty.Types.I32, c), InferVarConst)
	check(ty.NewSlice(infcx.NextFloatVar(base.Span{})), InferVarFloat)
	mustEq(t, infcx, x, i)
	mustEq(t, infcx, i, ty.Types.U16)
	if got := resolved(t, infcx, e.vecOf(x)); got != e.vecOf(ty.Types.U16) {
		t.Fatal(got)
	}
	// ResolveVarsIfPossible leaves unknown variables as their roots.
	a, b := infcx.NextTyVar(base.Span{}), infcx.NextTyVar(base.Span{})
	mustEq(t, infcx, b, a)
	if got := ResolveVarsIfPossible(infcx, e.pairOf(b, x)); got != e.pairOf(a, ty.Types.U16) {
		t.Fatalf("resolve %v", got)
	}
}

func TestOpaqueTypes(t *testing.T) {
	e := newTestEnv(t)
	infcx := e.infcx()
	op := e.opaque(ty.Types.U8)
	obls := mustEq(t, infcx, op, e.vecOf(ty.Types.U8))
	// Hidden type registered; WF + item bounds (Tr, and the projection
	// replaced by a fresh variable with a projection goal).
	h, ok := infcx.LookupOpaqueHiddenType(OpaqueTypeKey{Def: e.opq, Args: op.Args()})
	if !ok || h.Ty != e.vecOf(ty.Types.U8) {
		t.Fatalf("hidden type %v %v", h, ok)
	}
	kinds := map[ty.PredicateKind]int{}
	for _, o := range obls {
		kinds[o.Predicate.Kind()]++
	}
	if kinds[ty.PredWellFormed] != 1 || kinds[ty.PredTrait] != 1 || kinds[ty.PredProjection] != 1 {
		t.Fatalf("obligations %v", obls)
	}
	for _, o := range obls {
		if tp, ok := o.Predicate.AsTrait(); ok && tp.SelfTy() != e.vecOf(ty.Types.U8) {
			t.Fatalf("bound not on the hidden type: %v", o.Predicate)
		}
	}
	// A second use with a variable is equated with the first hidden type.
	x := infcx.NextTyVar(base.Span{})
	mustEq(t, infcx, e.vecOf(x), op)
	if infcx.ShallowResolve(x) != ty.Types.U8 {
		t.Fatalf("second use: x = %v", infcx.ShallowResolve(x))
	}
	if _, err := at(infcx).Eq(DefineOpaqueTypesYes, op, e.vecOf(ty.Types.I8)); err == nil {
		t.Fatal("conflicting hidden type")
	}
	// Opaques this body does not define are rigid.
	other := ty.NewOpaque(e.other, ty.GenericArgs{})
	mustFail(t, infcx, other, ty.Types.U8, ErrSorts)
	// DefineOpaqueTypes::No treats the opaque structurally.
	if _, err := at(infcx).Eq(DefineOpaqueTypesNo, e.opaque(ty.Types.I32), ty.Types.I32); err == nil {
		t.Fatal("opaque defined with DefineOpaqueTypesNo")
	}
	// Outside Typeck nothing can be defined.
	pa := NewBuilder(e.tcx).Build(ty.PostAnalysis)
	if pa.CanDefineOpaqueTy(e.opq) {
		t.Fatal("post-analysis defines opaques")
	}
	// replace_opaque_types_with_inference_vars.
	r := ReplaceOpaqueTypesWithInferenceVars(infcx, e.vecOf(e.opaque(ty.Types.Bool)), e.body, base.Span{}, ty.EmptyParamEnv)
	if r.Value.Args().TypeAt(0).Kind() != ty.Infer || len(r.Obligations) == 0 || r.Obligations[0].Cause.CodeKind() != CauseOpaqueReturnType {
		t.Fatalf("replace opaques %v", r)
	}
	n := len(infcx.CloneOpaqueTypes())
	taken := infcx.TakeOpaqueTypes()
	if len(taken) != n || n != 2 || infcx.HasOpaqueTypesInStorage() {
		t.Fatalf("take opaque types %d %d", len(taken), n)
	}
	// Coherence: opaques force ambiguity.
	co := NewBuilder(e.tcx).Build(ty.TypingMode{Kind: ty.TypingCoherence})
	obls, err := at(co).Eq(DefineOpaqueTypesYes, other, ty.Types.U8)
	if err != nil || len(obls) == 0 || obls[0].Predicate != ty.AmbiguousPredicate {
		t.Fatalf("coherence %v %v", obls, err)
	}
}

func TestFreshener(t *testing.T) {
	e := newTestEnv(t)
	infcx := e.infcx()
	x, y := infcx.NextTyVar(base.Span{}), infcx.NextTyVar(base.Span{})
	i := infcx.NextIntVar()
	c := infcx.NextConstVar(base.Span{})
	v := ty.NewTup(y, x, y, i, ty.NewArray(x, c), ty.NewArray(y, c))
	f := NewTypeFreshener(infcx)
	got := Freshen(f, v)
	f0 := ty.NewInfer(ty.InferTy{Kind: ty.FreshTy, Index: 0})
	f1 := ty.NewInfer(ty.InferTy{Kind: ty.FreshTy, Index: 1})
	fi := ty.NewInfer(ty.InferTy{Kind: ty.FreshIntTy, Index: 2})
	fc := ty.NewInferConst(ty.InferConst{Kind: ty.FreshConst, Index: 0})
	want := ty.NewTup(f0, f1, f0, fi, ty.NewArray(f1, fc), ty.NewArray(f0, fc))
	if got != want {
		t.Fatalf("freshen = %v, want %v", got, want)
	}
	// Deterministic across fresheners and after Reset.
	if g2 := Freshen(NewTypeFreshener(infcx), v); g2 != want {
		t.Fatal("not deterministic")
	}
	f.Reset()
	if g3 := Freshen(f, v); g3 != want {
		t.Fatal("reset")
	}
	// Unified variables share a fresh variable; known ones are replaced.
	mustEq(t, infcx, x, y)
	mustEq(t, infcx, i, ty.Types.U8)
	f.Reset()
	if g := Freshen(f, ty.NewTup(x, y, i)); g != ty.NewTup(f0, f0, ty.Types.U8) {
		t.Fatalf("after unification %v", g)
	}
	if infcx.ShallowResolve(x) == x && infcx.ShallowResolve(y) == y {
		t.Fatal("unify")
	}
}

func TestTyOrConstInferVarChanged(t *testing.T) {
	e := newTestEnv(t)
	infcx := e.infcx()
	x := infcx.NextTyVar(base.Span{})
	y := infcx.NextTyVar(base.Span{})
	vx, _ := TyOrConstInferVarFromTy(x)
	if infcx.TyOrConstInferVarChanged(vx) || !infcx.IsTyInferVarDefinitelyUnchanged(vx) {
		t.Fatal("fresh var changed")
	}
	mustEq(t, infcx, x, y)
	if infcx.TyOrConstInferVarChanged(vx) {
		t.Fatal("var-var unification is not a change")
	}
	mustEq(t, infcx, y, ty.Types.Bool)
	if !infcx.TyOrConstInferVarChanged(vx) || infcx.IsTyInferVarDefinitelyUnchanged(vx) {
		t.Fatal("instantiated var unchanged")
	}
	c := infcx.NextConstVar(base.Span{})
	vc, _ := TyOrConstInferVarFromArg(ty.ConstArg(c))
	if infcx.TyOrConstInferVarChanged(vc) {
		t.Fatal("const changed")
	}
	if _, err := at(infcx).EqConst(DefineOpaqueTypesYes, c, usize(2)); err != nil || !infcx.TyOrConstInferVarChanged(vc) {
		t.Fatal("const not changed")
	}
}

func TestClosureKindAndForks(t *testing.T) {
	e := newTestEnv(t)
	infcx := e.infcx()
	k := infcx.NextTyVar(base.Span{})
	cl := ty.NewClosure(e.closure, ty.NewArgsFromTys(k, ty.Types.Unit, ty.Types.Unit))
	if _, ok := infcx.ClosureKind(cl); ok {
		t.Fatal("unknown kind")
	}
	fork := infcx.Fork()
	mustEq(t, infcx, k, ty.FromClosureKind(ty.ClosureFnMut))
	if kind, ok := infcx.ClosureKind(cl); !ok || kind != ty.ClosureFnMut {
		t.Fatal("closure kind")
	}
	if _, ok := fork.ClosureKind(cl); ok {
		t.Fatal("fork shares state")
	}
}

func TestCrateViewTravels(t *testing.T) {
	e := newTestEnv(t)
	view := ty.ViewOf(e.body)
	if view.IsWholeProgram() {
		t.Fatal("body view is whole program")
	}
	infcx := e.infcx()
	if infcx.View() != view {
		t.Fatalf("Typeck view %v", infcx.View())
	}
	// typing_env erases the body anchor but keeps the view.
	te := infcx.TypingEnv(ty.EmptyParamEnv)
	if te.View() != view || te.Mode.Anchor.IsValid() || te.Mode.Kind != ty.TypingTypeck {
		t.Fatalf("TypingEnv %+v", te)
	}
	pt := NewBuilder(e.tcx).Build(ty.PostTypeckFor(e.body))
	if te := pt.TypingEnv(ty.EmptyParamEnv); te.View() != view || te.Mode.Kind != ty.TypingTypeck || te.Mode.Anchor.IsValid() {
		t.Fatalf("PostTypeck TypingEnv %+v", te)
	}
	// Forks keep the view; analysis modes without a view inherit it,
	// whole-program modes keep theirs.
	if infcx.Fork().View() != view {
		t.Fatal("Fork view")
	}
	if f := infcx.ForkWithTypingMode(ty.TypingMode{Kind: ty.TypingTypeck, Anchor: base.NoDef}); f.View() != view {
		t.Fatal("ForkWithTypingMode analysis view")
	}
	if f := infcx.ForkWithTypingMode(ty.TypingMode{Kind: ty.TypingCoherence}); !f.View().IsWholeProgram() {
		t.Fatal("ForkWithTypingMode coherence view")
	}
	// BuildWithTypingEnv takes the env's view; non-body analysis needs no
	// defining opaque types.
	nb, _ := NewBuilder(e.tcx).BuildWithTypingEnv(ty.NonBodyAnalysisEnv(e.vec, ty.EmptyParamEnv))
	if nb.View() != ty.ViewOf(e.vec) || nb.CanDefineOpaqueTy(e.opq) {
		t.Fatalf("non-body analysis %v", nb.View())
	}
	if pa, _ := NewBuilder(e.tcx).BuildWithTypingEnv(ty.PostAnalysisEnv(ty.EmptyParamEnv)); !pa.View().IsWholeProgram() || !pa.TypingEnv(ty.EmptyParamEnv).View().IsWholeProgram() {
		t.Fatal("post-analysis view")
	}
}
