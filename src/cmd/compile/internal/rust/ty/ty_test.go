package ty

import (
	"slices"
	"sync"
	"testing"

	"cmd/compile/internal/rust/base"
)

func def(k, i uint32) base.DefId { return base.DefId{Krate: base.CrateNum(k), Index: base.DefIndex(i)} }

var testAdt = NewAdtDef(def(0, 1), AdtStruct, []VariantDef{{Def: def(0, 1), Name: "S"}}, ReprOptions{}, 0)
var testAdt2 = NewAdtDef(def(0, 2), AdtEnum, nil, ReprOptions{}, 0)

// buildComplex builds the same deeply nested type from scratch.
func buildComplex(i int) *Ty {
	p := NewParam(0, "T")
	n := NewParamConst(1, "N")
	sig := NewFnSig([]*Ty{NewImmRef(p), NewArray(Types.U8, n)}, NewTup(Types.Bool, Types.Char), false, Unsafe, AbiC)
	preds := NewExistentialPredicates(
		ExAutoTraitPred(def(0, 9)),
		ExTraitPred(ExistentialTraitRef{Def: def(0, 7), Args: NewArgsFromTys(Types.U32)}),
		ExProjectionPred(ExistentialProjection{Def: def(0, 8), Args: NewArgsFromTys(Types.U32), Term: TypeTerm(p)}),
	)
	inner := NewAdt(testAdt, NewArgs(TypeArg(NewFnPtr(sig)), TypeArg(NewDynamic(preds)), ConstArg(NewUsizeConst(uint64(i%1)+4))))
	return NewSlice(NewMutPtr(NewTup(inner, NewProjection(def(0, 3), NewArgsFromTys(inner, Types.I64)))))
}

func TestInternConcurrent(t *testing.T) {
	const G = 64
	results := make([]*Ty, G)
	var wg sync.WaitGroup
	for g := range G {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var last *Ty
			for i := range 200 {
				x := buildComplex(i)
				if last != nil && x != last {
					t.Errorf("goroutine %d: different pointers for equal types", g)
					return
				}
				last = x
				// Interleave unique types to exercise inserts.
				NewArrayUsize(NewParam(uint32(g), "P"), uint64(i))
			}
			results[g] = last
		}()
	}
	wg.Wait()
	for g := 1; g < G; g++ {
		if results[g] != results[0] {
			t.Fatalf("goroutine %d produced a different pointer", g)
		}
	}
	if NewArrayUsize(NewParam(3, "P"), 7) != NewArrayUsize(NewParam(3, "P"), 7) {
		t.Fatal("array types not interned")
	}
}

func TestInternIdentity(t *testing.T) {
	if NewTup() != Types.Unit || NewTupFromList(TyList{}) != Types.Unit {
		t.Error("unit not canonical")
	}
	if NewInt(I32) != Types.I32 || NewUint(Usize) != Types.Usize || NewFloat(F64) != Types.F64 {
		t.Error("primitive constructors")
	}
	if NewRef(Types.U8, Mut) == NewRef(Types.U8, Immut) {
		t.Error("mutability ignored")
	}
	if NewParam(0, "T") == NewParam(0, "U") {
		t.Error("param name ignored")
	}
	if NewArgsFromTys(Types.U8) != NewArgs(TypeArg(Types.U8)) {
		t.Error("args not interned")
	}
	// An Adt type's identity is its def and args, not the AdtDef pointer.
	other := *testAdt
	if NewAdt(&other, GenericArgs{}) != NewAdt(testAdt, GenericArgs{}) {
		t.Error("Adt identity depends on AdtDef pointer")
	}
	if NewValueConst(Types.U8, LeafValTree(NewScalarInt(base.U128From64(300), 1))) != u8c(44) {
		t.Error("scalar not truncated/interned")
	}
	ids := map[uint32]bool{}
	for _, x := range []*Ty{Types.Bool, Types.Char, Types.Unit, Types.Never, Types.U8, Types.I8, NewSlice(Types.U8)} {
		if ids[x.ID()] {
			t.Errorf("duplicate id %d", x.ID())
		}
		ids[x.ID()] = true
	}
}

func TestFlags(t *testing.T) {
	p := NewParam(0, "T")
	cases := []struct {
		ty   *Ty
		want TypeFlags
	}{
		{Types.U8, 0},
		{p, HasTyParam},
		{NewSlice(NewImmRef(p)), HasTyParam},
		{NewArray(Types.U8, NewParamConst(0, "N")), HasCtParam},
		{NewTyVar(1), HasTyInfer},
		{NewInfer(InferTy{FreshTy, 0}), HasTyFresh},
		{NewProjection(def(0, 3), NewArgsFromTys(p)), HasTyProjection | HasTyParam},
		{NewOpaque(def(0, 3), GenericArgs{}), HasTyOpaque},
		{NewAlias(AliasTy{Kind: Free, Def: def(0, 3)}), HasTyFreeAlias},
		{NewAlias(AliasTy{Kind: Inherent, Def: def(0, 3), Args: NewArgsFromTys(Types.U8)}), HasTyInherent},
		{NewTup(Types.Error, Types.U8), HasError},
		{NewCoroutine(def(0, 4), NewCoroutineArgs(GenericArgs{}, Types.Unit, Types.Unit, Types.Unit, Types.Unit, Types.Unit).Args), HasTyCoroutine},
		{NewArray(Types.U8, NewUnevaluatedConst(UnevaluatedConst{Def: def(0, 5)})), HasCtProjection},
		{NewFnPtr(NewFnSig([]*Ty{p}, NewIntVar(0), false, Safe, AbiRust)), HasTyParam | HasTyInfer},
		{NewDynamic(NewExistentialPredicates(ExTraitPred(ExistentialTraitRef{Def: def(0, 6), Args: NewArgsFromTys(p)}))), HasTyParam},
		{NewPat(Types.U8, NewRangePattern(NewParamConst(0, "A"), u8c(9))), HasCtParam},
	}
	for _, c := range cases {
		if c.ty.Flags() != c.want {
			t.Errorf("%v: flags %b, want %b", c.ty, c.ty.Flags(), c.want)
		}
	}
	if !NewSlice(p).HasParam() || NewSlice(Types.U8).HasParam() || !NewTyVar(0).HasInfer() {
		t.Error("flag helpers")
	}
	pr := NewTraitRef(def(0, 6), TypeArg(p)).ToPredicate()
	if pr.Flags() != HasTyParam {
		t.Errorf("predicate flags %b", pr.Flags())
	}
}

func TestSubstitution(t *testing.T) {
	T0, U1 := NewParam(0, "T"), NewParam(1, "U")
	N2 := NewParamConst(2, "N")
	// Vec-like<Option-like<T>, [U; N]> with nested generics and consts.
	nested := NewAdt(testAdt, NewArgs(TypeArg(NewAdt(testAdt2, NewArgsFromTys(T0))), TypeArg(NewArray(U1, N2)), ConstArg(N2)))
	args := NewArgs(TypeArg(NewImmRef(Types.Str)), TypeArg(NewTup(T0)), ConstArg(NewUsizeConst(4)))
	got := Instantiate(nested, args)
	want := NewAdt(testAdt, NewArgs(TypeArg(NewAdt(testAdt2, NewArgsFromTys(NewImmRef(Types.Str)))),
		TypeArg(NewArray(NewTup(T0), NewUsizeConst(4))), ConstArg(NewUsizeConst(4))))
	if got != want {
		t.Fatalf("Instantiate = %v, want %v", got, want)
	}
	// Substitution is not recursive: the T inside the argument stays.
	if !got.HasParam() {
		t.Error("expected parameter from argument to remain")
	}
	// Fast path: no params, same pointer, no traversal.
	g := NewSlice(Types.U8)
	if Instantiate(g, args) != g {
		t.Error("fast path")
	}
	// Signatures, predicates, trait refs, clauses.
	sig := NewFnSig([]*Ty{T0, NewArray(Types.U8, N2)}, U1, false, Safe, AbiRust)
	if s := Instantiate(sig, args); s.Input(0) != NewImmRef(Types.Str) || s.Input(1) != NewArrayUsize(Types.U8, 4) || s.Output() != NewTup(T0) {
		t.Errorf("sig = %v", s)
	}
	pr := NewProjectionPredicate(ProjectionPredicate{Alias: AliasTerm{Kind: ProjectionTy, Def: def(0, 3), Args: NewArgsFromTys(T0)}, Term: TypeTerm(U1)})
	ip := Instantiate(pr, args)
	if pp := ip.Projection(); pp.Alias.SelfTy() != NewImmRef(Types.Str) || pp.Term.Ty() != NewTup(T0) {
		t.Errorf("predicate = %v", ip)
	}
	cl := NewClauses(pr, NewTraitRef(def(0, 6), TypeArg(U1)).ToPredicate())
	if c := Instantiate(cl, args); c.Slice()[0] != ip {
		t.Error("clauses")
	}
	env := NewParamEnv(pr)
	if Instantiate(env, args).CallerBounds.Slice()[0] != ip {
		t.Error("param env")
	}
	// Dynamic types are re-canonicalized after folding.
	dyn := NewDynamic(NewExistentialPredicates(ExTraitPred(ExistentialTraitRef{Def: def(0, 7), Args: NewArgsFromTys(T0)})))
	if Instantiate(dyn, args).Preds().Slice()[0].Args.TypeAt(0) != NewImmRef(Types.Str) {
		t.Error("dyn")
	}
	// Unevaluated consts are substituted in their args.
	uc := NewUnevaluatedConst(UnevaluatedConst{Def: def(0, 5), Args: NewArgsFromTys(T0)})
	if Instantiate(uc, args).Unevaluated().Args.TypeAt(0) != NewImmRef(Types.Str) {
		t.Error("unevaluated const")
	}
	// Out-of-range and kind-mismatch parameters are bugs.
	mustICE(t, func() { Instantiate(NewParam(5, "X"), args) })
	mustICE(t, func() { Instantiate(NewParam(2, "X"), args) })
}

func mustICE(t *testing.T, f func()) {
	t.Helper()
	defer func() {
		r := recover()
		if _, ok := r.(*base.ICE); !ok {
			t.Errorf("expected ICE, got %v", r)
		}
	}()
	f()
}

func TestBottomUpFolderAndWalk(t *testing.T) {
	ty := NewTup(Types.U8, NewSlice(Types.U8), NewArrayUsize(Types.U16, 2))
	f := &BottomUpFolder{TyOp: func(x *Ty) *Ty {
		if x == Types.U8 {
			return Types.I8
		}
		return x
	}}
	if got := Instantiate(ty, GenericArgs{}); got != ty {
		t.Error("identity instantiate")
	}
	if got := ty.FoldWith(f); got != NewTup(Types.I8, NewSlice(Types.I8), NewArrayUsize(Types.U16, 2)) {
		t.Errorf("BottomUpFolder = %v", got)
	}
	var seen []string
	for a := range ty.Walk() {
		seen = append(seen, a.String())
	}
	want := []string{"(u8, [u8], [u16; 2])", "u8", "[u8]", "[u16; 2]", "u16", "2", "usize"}
	if !slices.Equal(seen, want) {
		t.Errorf("walk = %q, want %q", seen, want)
	}
	w := NewWalker(TypeArg(ty))
	w.Next()
	w.Next() // u8
	w.Next() // [u8]
	w.SkipCurrentSubtree()
	if a, _ := w.Next(); a.Ty() != NewArrayUsize(Types.U16, 2) {
		t.Errorf("after skip: %v", a)
	}
}

func TestClosureArgs(t *testing.T) {
	parent := NewArgsFromTys(NewParam(0, "T"))
	sig := NewFnPtr(NewFnSig([]*Ty{NewTup(Types.U8)}, Types.Bool, false, Safe, AbiRustCall))
	up := NewTup(NewImmRef(Types.Str))
	ca := NewClosureArgs(parent, FromClosureKind(ClosureFnMut), sig, up)
	if ca.ParentArgs() != parent || ca.Kind() != ClosureFnMut || ca.SigAsFnPtrTy() != sig || ca.Sig() != sig.FnSig() ||
		ca.TupledUpvarsTy() != up || len(ca.UpvarTys()) != 1 {
		t.Errorf("closure args view: %v", ca.Args)
	}
	if NewClosureArgs(parent, NewTyVar(0), sig, NewTyVar(1)).UpvarTys() != nil {
		t.Error("unknown upvars should be empty")
	}
	if _, ok := NewTyVar(0).ToOptClosureKind(); ok {
		t.Error("infer closure kind")
	}

	co := NewCoroutineArgs(parent, Types.Unit, Types.U8, Types.U16, Types.U32, up)
	g := co.Sig()
	if co.ParentArgs() != parent || co.KindTy() != Types.Unit || g.ResumeTy != Types.U8 || g.YieldTy != Types.U16 ||
		g.ReturnTy != Types.U32 || co.TupledUpvarsTy() != up {
		t.Errorf("coroutine args view: %v", co.Args)
	}
	coTy := NewCoroutine(def(0, 11), co.Args)
	if coTy.CoroutineArgs().ReturnTy() != Types.U32 {
		t.Error("Ty.CoroutineArgs")
	}

	parts := NewFnPtr(NewFnSig([]*Ty{Types.Unit, NewTup(Types.I8)}, NewTup(Types.Unit, Types.I64), false, Safe, AbiRust))
	byRef := NewFnPtr(NewFnSig(nil, NewTup(NewImmRef(Types.U32)), false, Safe, AbiRust))
	cc := NewCoroutineClosureArgs(parent, FromClosureKind(ClosureFn), parts, NewTup(Types.U32), byRef)
	s := cc.CoroutineClosureSig()
	if cc.ParentArgs() != parent || cc.Kind() != ClosureFn || s.TupledInputsTy != NewTup(Types.I8) || s.ResumeTy != Types.Unit ||
		s.YieldTy != Types.Unit || s.ReturnTy != Types.I64 || cc.CoroutineCapturesByRefTy() != byRef {
		t.Errorf("coroutine-closure view: %+v", s)
	}
	fnMut := s.ToCoroutineGivenKindAndUpvars(parent, def(0, 12), ClosureFnMut, cc.TupledUpvarsTy(), byRef)
	if got := fnMut.CoroutineArgs(); got.KindTy() != Types.I16 || got.TupledUpvarsTy() != NewTup(Types.I8, NewImmRef(Types.U32)) {
		t.Errorf("FnMut coroutine: %v", fnMut)
	}
	fnOnce := s.ToCoroutineGivenKindAndUpvars(parent, def(0, 12), ClosureFnOnce, cc.TupledUpvarsTy(), byRef)
	if got := fnOnce.CoroutineArgs(); got.KindTy() != Types.I32 || got.TupledUpvarsTy() != NewTup(Types.I8, Types.U32) {
		t.Errorf("FnOnce coroutine: %v", fnOnce)
	}
	mustICE(t, func() { ClosureArgs{NewArgsFromTys(Types.U8)}.KindTy() })
}

func TestExistentialPredicateOrdering(t *testing.T) {
	principal := ExTraitPred(ExistentialTraitRef{Def: def(1, 50), Args: NewArgsFromTys(Types.U8)})
	projB := ExProjectionPred(ExistentialProjection{Def: def(1, 60), Term: TypeTerm(Types.U8)})
	projA := ExProjectionPred(ExistentialProjection{Def: def(1, 55), Term: TypeTerm(Types.U16)})
	send := ExAutoTraitPred(def(0, 3))
	sync := ExAutoTraitPred(def(0, 4))
	a := NewExistentialPredicates(sync, projB, send, principal, projA, sync)
	b := NewExistentialPredicates(projA, principal, send, projB, sync)
	if a != b {
		t.Fatal("permutations of the same bounds intern differently")
	}
	want := []ExistentialPredicate{principal, projA, projB, send, sync}
	if !slices.Equal(a.Slice(), want) {
		t.Errorf("order = %v", a.Slice())
	}
	if NewDynamic(a) != NewDynamic(b) {
		t.Error("dyn types differ")
	}
	if p, ok := a.PrincipalDefId(); !ok || p != def(1, 50) {
		t.Error("principal")
	}
	if got := a.AutoTraits(); !slices.Equal(got, []base.DefId{def(0, 3), def(0, 4)}) {
		t.Errorf("auto traits = %v", got)
	}
	if len(a.ProjectionBounds()) != 2 {
		t.Error("projection bounds")
	}
	mustICE(t, func() { NewExistentialPredicates(principal, ExTraitPred(ExistentialTraitRef{Def: def(1, 51)})) })
}

func TestSimplifyAndDeepReject(t *testing.T) {
	p := NewParam(0, "T")
	q := NewParam(1, "U")
	adt := NewAdt(testAdt, NewArgsFromTys(Types.U8))
	adtP := NewAdt(testAdt, NewArgsFromTys(p))
	proj := NewProjection(def(0, 3), NewArgsFromTys(p))
	simp := []struct {
		ty    *Ty
		treat TreatParams
		want  SimplifiedType
		ok    bool
	}{
		{Types.U8, TreatParamsInstantiateWithInfer, SimplifiedType{Kind: SimpUint, Sub: uint8(U8)}, true},
		{adt, TreatParamsInstantiateWithInfer, SimplifiedType{Kind: SimpAdt, Def: testAdt.Did}, true},
		{NewImmRef(p), TreatParamsInstantiateWithInfer, SimplifiedType{Kind: SimpRef, Sub: uint8(Immut)}, true},
		{NewTup(p, p), TreatParamsInstantiateWithInfer, SimplifiedType{Kind: SimpTuple, N: 2}, true},
		{NewFnPtr(NewFnSig([]*Ty{p}, p, false, Safe, AbiRust)), TreatParamsInstantiateWithInfer, SimplifiedType{Kind: SimpFunction, N: 1}, true},
		{NewFnDef(def(0, 9), GenericArgs{}), TreatParamsInstantiateWithInfer, SimplifiedType{Kind: SimpClosure, Def: def(0, 9)}, true},
		{NewPat(Types.U32, NotNullPattern), TreatParamsInstantiateWithInfer, SimplifiedType{Kind: SimpUint, Sub: uint8(U32)}, true},
		{p, TreatParamsInstantiateWithInfer, SimplifiedType{}, false},
		{p, TreatParamsAsRigid, SimplifiedType{Kind: SimpPlaceholder}, true},
		{proj, TreatParamsInstantiateWithInfer, SimplifiedType{}, false},
		{proj, TreatParamsAsRigid, SimplifiedType{Kind: SimpPlaceholder}, true},
		{NewProjection(def(0, 3), NewArgsFromTys(NewTyVar(0))), TreatParamsAsRigid, SimplifiedType{}, false},
		{NewTyVar(0), TreatParamsAsRigid, SimplifiedType{}, false},
		{NewDynamic(NewExistentialPredicates(ExAutoTraitPred(def(0, 3)))), TreatParamsAsRigid, SimplifiedType{Kind: SimpMarkerTraitObject}, true},
		{NewDynamic(NewExistentialPredicates(ExTraitPred(ExistentialTraitRef{Def: def(0, 7)}))), TreatParamsAsRigid, SimplifiedType{Kind: SimpTrait, Def: def(0, 7)}, true},
	}
	for _, c := range simp {
		got, ok := SimplifyType(c.ty, c.treat)
		if ok != c.ok || got != c.want {
			t.Errorf("SimplifyType(%v, %d) = %+v,%v want %+v,%v", c.ty, c.treat, got, ok, c.want, c.ok)
		}
	}

	rej := []struct {
		d        DeepReject
		lhs, rhs *Ty
		want     bool
	}{
		{RelateRigidInfer, adt, adtP, true},                          // impl param unifies with u8
		{RelateRigidRigid, adt, adtP, false},                         // rigid param does not
		{RelateRigidInfer, adtP, adt, false},                         // obligation param is rigid
		{RelateInferInfer, adtP, adt, true},                          // coherence: both infer
		{RelateRigidRigid, adtP, adtP, true},                         // identical
		{RelateRigidRigid, p, q, false},                              // distinct rigid params
		{RelateRigidInfer, NewImmRef(Types.U8), NewMutRef(p), false}, // mutability
		{RelateRigidInfer, NewTup(Types.U8), NewTup(Types.U8, p), false},
		{RelateRigidRigid, proj, Types.U8, true}, // aliases may unify with anything
		{RelateRigidRigid, Types.U8, proj, true},
		{RelateRigidRigid, NewIntVar(0), Types.U8, true},
		{RelateRigidRigid, NewIntVar(0), Types.F32, false},
		{RelateRigidRigid, NewFloatVar(0), Types.F32, true},
		{RelateRigidRigid, Types.Bool, NewIntVar(0), false},
		{RelateRigidRigid, NewArrayUsize(Types.U8, 3), NewArrayUsize(Types.U8, 4), false},
		{RelateRigidInfer, NewArrayUsize(Types.U8, 3), NewArray(Types.U8, NewParamConst(0, "N")), true},
		{RelateRigidRigid, NewArrayUsize(Types.U8, 3), NewArray(Types.U8, NewUnevaluatedConst(UnevaluatedConst{Def: def(0, 5)})), true},
		{RelateRigidRigid, Types.Error, Types.U8, true},
		{RelateRigidRigid, NewSlice(Types.U8), NewArrayUsize(Types.U8, 1), false},
		{RelateRigidRigid, NewFnPtr(NewFnSig(nil, Types.Unit, false, Safe, AbiRust)), NewFnPtr(NewFnSig(nil, Types.Unit, false, Unsafe, AbiRust)), false},
	}
	for _, c := range rej {
		if got := c.d.TypesMayUnify(c.lhs, c.rhs); got != c.want {
			t.Errorf("%+v.TypesMayUnify(%v, %v) = %v, want %v", c.d, c.lhs, c.rhs, got, c.want)
		}
	}
	// The depth limit makes deep types conservatively unify.
	deepL, deepR := Types.U8, Types.U16
	for range 10 {
		deepL, deepR = NewSlice(deepL), NewSlice(deepR)
	}
	if !RelateRigidRigid.TypesMayUnify(deepL, deepR) {
		t.Error("depth limit should give up and return true")
	}
	if RelateRigidRigid.TypesMayUnifyWithDepth(deepL, deepR, 20) {
		t.Error("with enough depth the types are rejected")
	}
	if !RelateRigidInfer.ArgsMayUnify(NewArgsFromTys(Types.U8, adt), NewArgsFromTys(p, adtP)) {
		t.Error("ArgsMayUnify")
	}

	var ti TraitImpls
	ti.Add(def(0, 100), SimplifiedType{}, false)
	st, _ := SimplifyType(adt, TreatParamsInstantiateWithInfer)
	ti.Add(def(0, 101), st, true)
	ti.Add(def(0, 102), SimplifiedType{Kind: SimpBool}, true)
	var got []base.DefId
	ti.ForEachRelevantImpl(adt, func(i base.DefId) bool { got = append(got, i); return true })
	if !slices.Equal(got, []base.DefId{def(0, 101), def(0, 100)}) {
		t.Errorf("relevant impls for adt = %v", got)
	}
	got = nil
	ti.ForEachRelevantImpl(p, func(i base.DefId) bool { got = append(got, i); return true })
	if !slices.Equal(got, []base.DefId{def(0, 100)}) {
		t.Errorf("relevant impls for param = %v", got)
	}
	got = nil
	ti.ForEachRelevantImpl(NewTyVar(0), func(i base.DefId) bool { got = append(got, i); return true })
	if !slices.Equal(got, []base.DefId{def(0, 101), def(0, 102), def(0, 100)}) {
		t.Errorf("relevant impls for type variable = %v", got)
	}
	got = nil
	ti.ForEachRelevantImpl(adt, func(i base.DefId) bool { got = append(got, i); return false })
	if len(got) != 1 {
		t.Errorf("early stop visited %v", got)
	}
}

func TestGenericsHelpers(t *testing.T) {
	e := newMockEnv()
	tr := e.trait("c::Tr", tp("A"))
	m := e.child(tr, DPValueNs, "m")
	e.setGenerics(m, tr, false, tp("B"), cp("N"))
	g := e.GenericsOf(m)
	if g.Count() != 4 || g.ParentCount != 2 || !g.HasSelf || g.HasOwnSelf() {
		t.Fatalf("generics %+v", g)
	}
	if g.ParamAt(e, 1).Name != "A" || g.ParamAt(e, 3).Name != "N" {
		t.Error("ParamAt")
	}
	id := IdentityArgs(e, m)
	if id.Len() != 4 || id.TypeAt(0) != NewParam(0, "Self") || id.ConstAt(3) != NewParamConst(3, "N") {
		t.Errorf("identity = %v", id)
	}
	if tr2 := TraitRefFromAssoc(e, tr, id); tr2.Args.Len() != 2 {
		t.Error("TraitRefFromAssoc")
	}
	ext := NewArgsFromTys(Types.U8).ExtendTo(e, m, func(p *GenericParamDef, _ []GenericArg) GenericArg { return p.ToError() })
	if ext.Len() != 4 || ext.TypeAt(0) != Types.U8 || ext.TypeAt(1) != Types.Error || ext.ConstAt(3) != ErrorConst {
		t.Errorf("ExtendTo = %v", ext)
	}
	if r := id.RebaseOnto(e, tr, NewArgsFromTys(Types.I8, Types.I16)); r.TypeAt(0) != Types.I8 || r.Len() != 4 {
		t.Errorf("RebaseOnto = %v", r)
	}
	if id.TruncateTo(e.GenericsOf(tr)).Len() != 2 {
		t.Error("TruncateTo")
	}
	if idx, ok := g.ParamDefIdIndex(e, g.OwnParams[0].Def); !ok || idx != 2 {
		t.Error("ParamDefIdIndex")
	}
}

func TestDiscriminants(t *testing.T) {
	e := NewAdtDef(def(0, 1), AdtEnum, []VariantDef{
		{Name: "A", Discr: VariantDiscr{Kind: DiscrRelative}},
		{Name: "B", Discr: VariantDiscr{Kind: DiscrExplicit, Def: def(0, 7)}},
		{Name: "C", Discr: VariantDiscr{Kind: DiscrRelative, Offset: 1}},
	}, ReprOptions{HasInt: true, Int: IntegerType{Fixed: IntegerI8, Signed: true}}, 0)
	ds := e.Discriminants(func(base.DefId) base.Uint128 { return base.U128FromI64(-2) })
	if ds[0].Wrap() != base.U128From64(0) || ds[1].Wrap() != base.U128FromI64(-2) || ds[2].Wrap() != base.U128FromI64(-1) {
		t.Errorf("discriminants = %v", ds)
	}
	if ds[0].Ty != Types.I8 {
		t.Error("discr type")
	}
	if d, over := (Discr{Val: base.U128From64(127), Ty: Types.I8}).CheckedAdd(1); !over || d.Wrap() != base.U128FromI64(-128) {
		t.Errorf("i8 overflow: %v %v", d, over)
	}
	if d, over := (Discr{Val: base.U128From64(254), Ty: Types.U8}).CheckedAdd(1); over || d.Val != base.U128From64(255) {
		t.Errorf("u8 add: %v %v", d, over)
	}
	if d, over := (Discr{Val: base.U128From64(255), Ty: Types.U8}).CheckedAdd(1); !over || d.Val != base.U128From64(0) {
		t.Errorf("u8 overflow: %v %v", d, over)
	}
	if !e.IsEnum() || e.IsPayloadfree() != true || e.Repr.DiscrType().ToTy() != Types.I8 {
		t.Error("adt helpers")
	}
}

func TestStructuralHelpers(t *testing.T) {
	box := NewAdtDef(def(0, 20), AdtStruct, []VariantDef{{Def: def(0, 20)}}, ReprOptions{}, AdtIsBox)
	b := NewAdt(box, NewArgsFromTys(Types.U8, Types.Unit))
	if d, ok := b.BuiltinDeref(false); !ok || d != Types.U8 {
		t.Error("box deref")
	}
	if _, ok := NewImmPtr(Types.U8).BuiltinDeref(false); ok {
		t.Error("implicit raw deref")
	}
	if d, _ := NewImmPtr(Types.U8).BuiltinDeref(true); d != Types.U8 {
		t.Error("explicit raw deref")
	}
	if NewImmRef(NewMutRef(Types.Str)).PeelRefs() != Types.Str {
		t.Error("PeelRefs")
	}
	if !Types.U8.IsIntegral() || !NewIntVar(0).IsIntegral() || Types.F32.IsIntegral() || !NewFloatVar(0).IsFloatingPoint() {
		t.Error("numeric")
	}
	if !NewFnPtr(NewFnSig(nil, Types.Unit, false, Safe, AbiRust)).IsScalar() || NewTup(Types.U8).IsScalar() {
		t.Error("IsScalar")
	}
	if Types.Str.SequenceElementType() != Types.U8 || !NewImmRef(Types.Str).IsArraySlice() {
		t.Error("sequences")
	}
	if NewTup(Types.U8, Types.Str).IsTriviallySized() || !NewTup(Types.Str, Types.U8).IsTriviallySized() {
		t.Error("IsTriviallySized")
	}
	if d, ok := NewCoroutine(def(0, 3), NewCoroutineArgs(GenericArgs{}, Types.Unit, Types.Unit, Types.Unit, Types.Unit, Types.Unit).Args).DiscriminantTyShallow(); !ok || d != Types.U32 {
		t.Error("coroutine discriminant ty")
	}
	if a, ok := ParseAbi("C-unwind"); !ok || a != AbiCUnwind || !a.Unwind() || a.Name() != "C-unwind" {
		t.Error("ParseAbi")
	}
	if _, ok := ParseAbi("bogus"); ok {
		t.Error("ParseAbi bogus")
	}
	for i := range numAbis {
		if a, ok := ParseAbi(Abi(i).Name()); !ok || a != Abi(i) {
			t.Errorf("abi %d round trip", i)
		}
	}
}

func BenchmarkInternHit(b *testing.B) {
	buildComplex(0)
	b.ReportAllocs()
	for range b.N {
		buildComplex(0)
	}
}

func BenchmarkInternHitParallel(b *testing.B) {
	buildComplex(0)
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			buildComplex(0)
		}
	})
}

func BenchmarkNewRefHit(b *testing.B) {
	t := NewSlice(Types.U32)
	b.ReportAllocs()
	for range b.N {
		NewRef(t, Immut)
	}
}

func BenchmarkSubstitute(b *testing.B) {
	T0, U1 := NewParam(0, "T"), NewParam(1, "U")
	sig := NewFnSig([]*Ty{NewImmRef(T0), NewSlice(NewTup(T0, U1)), NewAdt(testAdt, NewArgsFromTys(U1))}, NewTup(U1, T0), false, Safe, AbiRust)
	args := NewArgsFromTys(NewAdt(testAdt2, NewArgsFromTys(Types.U8)), Types.Str)
	b.ReportAllocs()
	for range b.N {
		Instantiate(sig, args)
	}
}

func BenchmarkSubstituteNoParams(b *testing.B) {
	t := NewTup(Types.U8, NewSlice(Types.U16))
	args := NewArgsFromTys(Types.Str)
	b.ReportAllocs()
	for range b.N {
		Instantiate(t, args)
	}
}

func BenchmarkNewRefHitParallel(b *testing.B) {
	t := NewSlice(Types.U32)
	NewRef(t, Immut)
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			NewRef(t, Immut)
		}
	})
}

func BenchmarkListInternHit(b *testing.B) {
	tys := []*Ty{Types.U8, Types.U16, NewSlice(Types.U32)}
	NewTyList(tys...)
	b.ReportAllocs()
	for range b.N {
		NewTyList(tys...)
	}
}

// BenchmarkSubstituteIdentity instantiates a generic signature with its
// own parameters (identity args), the common case for polymorphic MIR.
func BenchmarkSubstituteIdentity(b *testing.B) {
	T0, U1 := NewParam(0, "T"), NewParam(1, "U")
	sig := NewFnSig([]*Ty{NewImmRef(T0), NewSlice(NewTup(T0, U1)), NewAdt(testAdt, NewArgsFromTys(U1))}, NewTup(U1, T0), false, Safe, AbiRust)
	args := NewArgsFromTys(T0, U1)
	b.ReportAllocs()
	for range b.N {
		Instantiate(sig, args)
	}
}

func BenchmarkInternMiss(b *testing.B) {
	b.ReportAllocs()
	for i := range b.N {
		NewRef(NewParam(uint32(i)+1<<20, "T"), Immut)
	}
}

func TestLookupParamTy(t *testing.T) {
	p := NewParam(3, "Zq")
	if lookupParamTy(3, "Zq") != p || lookupParamTy(3, "Zr") != nil || lookupParamTy(4, "Zq") != nil {
		t.Error("lookupParamTy")
	}
	if n := testing.AllocsPerRun(100, func() { lookupParamTy(3, "Zq") }); n != 0 {
		t.Errorf("allocs %v", n)
	}
}
