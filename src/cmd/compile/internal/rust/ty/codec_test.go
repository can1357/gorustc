package ty

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"sync"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
)

// rawHooks are in-process identity hooks: DefIds as (crate, index),
// symbols inline, spans as raw positions.
type rawHooks struct{ adts map[base.DefId]*AdtDef }

func (rawHooks) EncodeDefId(w *codec.Writer, d base.DefId) {
	w.Uvarint(uint64(d.Krate))
	w.Uvarint(uint64(d.Index))
}
func (rawHooks) EncodeSymbol(w *codec.Writer, s string) { w.String(s) }
func (rawHooks) EncodeSpan(w *codec.Writer, sp base.Span) {
	w.Uvarint(uint64(sp.Lo))
	w.Uvarint(uint64(sp.Hi))
	w.Uvarint(uint64(sp.Ctxt))
}
func (rawHooks) DecodeDefId(r *codec.Reader) base.DefId {
	k := base.CrateNum(r.Uvarint())
	return base.DefId{Krate: k, Index: base.DefIndex(r.Uvarint())}
}
func (rawHooks) DecodeSymbol(r *codec.Reader) string { return r.StringView() }
func (rawHooks) DecodeSpan(r *codec.Reader) base.Span {
	lo := base.Pos(r.Uvarint())
	hi := base.Pos(r.Uvarint())
	return base.Span{Lo: lo, Hi: hi, Ctxt: base.SyntaxCtxt(r.Uvarint())}
}
func (h rawHooks) AdtDef(d base.DefId) *AdtDef { return h.adts[d] }

func cdef(i uint32) base.DefId { return base.DefId{Krate: 1, Index: base.DefIndex(i)} }

// codecCorpus holds at least one value of every kind the codec models.
type codecCorpus struct {
	hooks     rawHooks
	tys       []*Ty
	consts    []*Const
	args      []GenericArgs
	preds     []*Predicate
	sigs      []*FnSig
	insts     []Instance
	generics  []*Generics
	gpreds    []*GenericPredicates
	adts      []*AdtDef
	traits    []*TraitDef
	headers   []*ImplTraitHeader
	assocs    []*AssocItems
	coroKinds []CoroutineKind
}

func newCodecCorpus() *codecCorpus {
	c := &codecCorpus{hooks: rawHooks{adts: map[base.DefId]*AdtDef{}}}
	T := NewParam(1, "T")
	N := NewParamConst(2, "N")
	usize3 := NewUsizeConst(3)
	strct := NewAdtDef(cdef(10), AdtStruct, []VariantDef{{
		Def: cdef(10), Name: "S", CtorDef: base.NoDef,
		Fields: []FieldDef{{Did: cdef(11), Name: "x", Vis: VisPublic, Value: base.NoDef},
			{Did: cdef(12), Name: "y", Vis: VisRestricted(cdef(0)), Safety: Unsafe, Value: cdef(13)}},
	}}, ReprOptions{Flags: ReprC | ReprTransparent, Align: 16, Pack: 2, FieldShuffleSeed: 99}, AdtIsFundamental)
	enum := NewAdtDef(cdef(20), AdtEnum, []VariantDef{
		{Def: cdef(21), Name: "A", HasCtor: true, CtorKind: base.CtorConst, CtorDef: cdef(22), Discr: VariantDiscr{Kind: DiscrExplicit, Def: cdef(23)}},
		{Def: cdef(24), Name: "B", HasCtor: true, CtorKind: base.CtorFn, CtorDef: cdef(25), Discr: VariantDiscr{Kind: DiscrRelative, Offset: 1},
			Fields: []FieldDef{{Did: cdef(26), Name: "0", Vis: VisPublic, Value: base.NoDef}}, FieldListNonExhaustive: true},
	}, ReprOptions{HasInt: true, Int: IntegerType{Fixed: IntegerI16, Signed: true}}, AdtIsVariantListNonExhaustive)
	union := NewAdtDef(cdef(30), AdtUnion, []VariantDef{{Def: cdef(30), Name: "U", CtorDef: base.NoDef}},
		ReprOptions{HasInt: true, Int: IntegerType{Pointer: true}}, 0)
	c.adts = []*AdtDef{strct, enum, union}
	for _, a := range c.adts {
		c.hooks.adts[a.Did] = a
	}
	sAdt := NewAdt(strct, NewArgsFromTys(T))
	eAdt := NewAdt(enum, NewArgs(TypeArg(Types.U8), ConstArg(N)))
	sig := NewFnSig([]*Ty{T, NewImmRef(Types.Str)}, Types.Bool, false, Safe, AbiRust)
	cSig := NewFnSig([]*Ty{NewMutPtr(Types.I8)}, Types.I32, true, Unsafe, AbiCUnwind)
	splat := NewFnSig([]*Ty{T, NewTup(Types.U8, Types.U16)}, Types.Unit, false, Safe, AbiRustCall).WithSplatted(1)
	c.sigs = []*FnSig{sig, cSig, splat, NewFnSig(nil, Types.Never, false, Safe, AbiX86Interrupt)}

	trait, assoc, assocC, auto1, auto2 := cdef(40), cdef(41), cdef(42), cdef(43), cdef(44)
	dyn := NewDynamic(NewExistentialPredicates(
		ExTraitPred(ExistentialTraitRef{Def: trait, Args: NewArgsFromTys(Types.U32)}),
		ExProjectionPred(ExistentialProjection{Def: assoc, Args: NewArgsFromTys(Types.U32), Term: TypeTerm(T)}),
		ExProjectionPred(ExistentialProjection{Def: assocC, Args: NewArgsFromTys(Types.U32), Term: ConstTerm(usize3)}),
		ExAutoTraitPred(auto2), ExAutoTraitPred(auto1)))
	autoOnly := NewDynamic(NewExistentialPredicates(ExAutoTraitPred(auto1)))

	branch := NewValueConst(NewImmRef(Types.Str), BranchValTree(
		NewValueConst(Types.U8, LeafValTree(NewScalarInt(base.U128From64('h'), 1))),
		NewValueConst(Types.U8, LeafValTree(NewScalarInt(base.U128From64('i'), 1)))))
	big := NewValueConst(Types.U128, LeafValTree(NewScalarInt(base.Uint128{Hi: ^uint64(0), Lo: 0x0123456789abcdef}, 16)))
	uneval := NewUnevaluatedConst(UnevaluatedConst{Def: cdef(50), Args: NewArgsFromTys(T)})
	c.consts = []*Const{N, usize3, NewBoolConst(true), big, branch, uneval, ErrorConst,
		NewInferConst(InferConst{ConstVar, 7}), NewInferConst(InferConst{FreshConst, 8}),
		NewValueConst(Types.Unit, ZSTValTree), NewValueConst(Types.Char, LeafValTree(ScalarIntFromChar('é'))),
		NewValueConst(NewAdt(strct, NewArgsFromTys(Types.U8)), BranchValTree(NewValueConst(Types.U8, LeafValTree(ZSTScalar))))}

	rng := NewRangePattern(NewIntConst(Types.U32, base.U128From64(1)), NewIntConst(Types.U32, base.U128From64(9)))
	or := NewOrPattern(rng, NewRangePattern(NewIntConst(Types.U32, base.U128From64(20)), NewIntConst(Types.U32, base.U128From64(30))))

	c.tys = []*Ty{
		Types.Bool, Types.Char, Types.Str, Types.Never, Types.Error, Types.Unit, Types.I128, Types.Usize, Types.F16,
		Types.SelfParam, Types.TraitObjectDummySelf, T, sAdt, eAdt, NewAdt(union, GenericArgs{}),
		NewForeign(cdef(60)), NewArray(Types.U8, usize3), NewArray(T, N), NewArray(sAdt, uneval),
		NewPat(Types.U32, rng), NewPat(Types.U32, or), NewPat(NewImmPtr(Types.U8), NotNullPattern),
		NewSlice(sAdt), NewImmPtr(T), NewMutPtr(NewSlice(T)), NewImmRef(Types.Str), NewMutRef(sAdt),
		NewFnDef(cdef(70), NewArgsFromTys(T, sAdt)), NewFnPtr(sig), NewFnPtr(cSig), NewFnPtr(splat),
		dyn, autoOnly, NewImmRef(dyn),
		NewClosure(cdef(80), NewArgsFromTys(T, Types.I8, NewFnPtr(sig), NewTup(T))),
		NewCoroutineClosure(cdef(81), NewArgsFromTys(T, Types.I16, NewFnPtr(sig), NewTup(), NewTup())),
		NewCoroutine(cdef(82), NewArgsFromTys(T, Types.Unit, Types.Unit, Types.Unit, NewTup())),
		NewCoroutineWitness(cdef(82), NewArgsFromTys(T)),
		NewTup(T, sAdt, NewImmRef(Types.Str)), NewTup(NewTup()),
		NewProjection(assoc, NewArgsFromTys(T, Types.U32)),
		NewAlias(AliasTy{Kind: Inherent, Def: cdef(90), Args: NewArgsFromTys(sAdt)}),
		NewOpaque(cdef(91), NewArgsFromTys(T)),
		NewAlias(AliasTy{Kind: Free, Def: cdef(92), Args: GenericArgs{}}),
		NewTyVar(3), NewIntVar(4), NewFloatVar(5),
		NewInfer(InferTy{FreshTy, 1}), NewInfer(InferTy{FreshIntTy, 2}), NewInfer(InferTy{FreshFloatTy, 3}),
		NewParam(0, "S2"),
	}
	c.args = []GenericArgs{{}, NewArgsFromTys(T), NewArgs(ConstArg(N), TypeArg(sAdt), ConstArg(branch)), NewArgsFromTys(Types.U8, Types.U8)}
	tr := TraitRef{Def: trait, Args: NewArgsFromTys(sAdt, Types.U32)}
	c.preds = []*Predicate{
		tr.ToPredicate(), NewTraitPredicate(TraitPredicate{TraitRef: tr, Polarity: Negative}),
		NewProjectionPredicate(ProjectionPredicate{Alias: AliasTerm{Kind: ProjectionTy, Def: assoc, Args: tr.Args}, Term: TypeTerm(T)}),
		NewProjectionPredicate(ProjectionPredicate{Alias: AliasTerm{Kind: ProjectionConst, Def: assocC, Args: tr.Args}, Term: ConstTerm(N)}),
		NewConstArgHasType(N, Types.Usize), NewWellFormed(TypeTerm(sAdt)), NewWellFormed(ConstTerm(uneval)),
		NewConstEvaluatable(uneval), NewDynCompatible(trait), NewSubtype(T, sAdt, true), NewSubtype(T, sAdt, false),
		NewCoerce(T, NewFnPtr(sig)), NewConstEquate(N, usize3), AmbiguousPredicate,
	}
	tags := []InstanceKind{
		Item(cdef(70)), {Tag: InstIntrinsic, Def: cdef(71)}, {Tag: InstLlvmIntrinsic, Def: cdef(72)},
		{Tag: InstVirtual, Def: cdef(73), Index: 5}, {Tag: InstVTableShim, Def: cdef(73)},
		{Tag: InstReifyShim, Def: cdef(74), Reify: ReifyVtable}, {Tag: InstReifyShim, Def: cdef(74)},
		{Tag: InstFnPtrShim, Def: cdef(75), Ty: NewFnPtr(sig)},
		{Tag: InstClosureOnceShim, Def: cdef(76), Def2: cdef(80), Flag: true},
		{Tag: InstConstructCoroutineInClosureShim, Def: cdef(81), Flag: true},
		{Tag: InstThreadLocalShim, Def: cdef(77)},
		{Tag: InstFutureDropPollShim, Def: cdef(78), Ty: NewCoroutine(cdef(82), GenericArgs{}), Ty2: NewCoroutine(cdef(83), GenericArgs{})},
		{Tag: InstDropGlue, Def: cdef(79), Ty: sAdt}, {Tag: InstDropGlue, Def: cdef(79)},
		{Tag: InstCloneShim, Def: cdef(84), Ty: NewTup(T, T)}, {Tag: InstFnPtrAsPtrShim, Def: cdef(85), Ty: NewFnPtr(sig)},
		{Tag: InstFnPtrFromPtrShim, Def: cdef(86), Ty: NewFnPtr(sig)}, {Tag: InstAsyncDropGlueCtorShim, Def: cdef(87), Ty: sAdt},
		{Tag: InstAsyncDropGlue, Def: cdef(88), Ty: NewCoroutine(cdef(82), GenericArgs{})},
		{Tag: InstVirtual, Def: cdef(73), Index: -1}, {Tag: InstItem},
	}
	for i, k := range tags {
		c.insts = append(c.insts, Instance{Def: k, Args: c.args[i%len(c.args)]})
	}

	c.generics = []*Generics{
		NewGenerics(base.NoDef, 0, nil, false),
		NewGenerics(trait, 1, []GenericParamDef{
			{Name: "T", Def: cdef(100), Index: 1, Kind: TypeParamKind, HasDefault: true},
			{Name: "N", Def: cdef(101), Index: 2, Kind: ConstParamKind, PureWrtDrop: true},
			{Name: "impl Trait", Def: base.NoDef, Index: 3, Kind: TypeParamKind, Synthetic: true},
		}, true),
	}
	c.generics[1].OwnLifetimes = 2
	c.gpreds = []*GenericPredicates{
		{Parent: base.NoDef},
		{Parent: trait, Predicates: []SpannedPredicate{{Pred: c.preds[0], Span: base.Span{Lo: 10, Hi: 20, Ctxt: 3}}, {Pred: c.preds[2]}}},
	}
	c.traits = []*TraitDef{
		{Def: trait},
		{Def: auto1, Safety: Unsafe, Constness: ConstnessConst, ParenSugar: true, HasAutoImpl: true, IsMarker: true,
			IsCoinductive: true, IsFundamental: true, SkipArrayDuringMethodDispatch: true, SkipBoxedSliceDuringMethodDispatch: true,
			SpecializationKind: SpecializationAlwaysApplicable, MustImplementOneOf: []string{"eq", "ne"},
			ForceDynIncompatible: true, DenyExplicitImpl: true},
	}
	c.headers = []*ImplTraitHeader{{TraitRef: tr}, {TraitRef: tr, Polarity: ImplNegative, Safety: Unsafe, Constness: ConstnessConst}}
	c.assocs = []*AssocItems{
		NewAssocItems(nil),
		NewAssocItems([]*AssocItem{
			{Def: assoc, Kind: AssocType, Name: "Item", Container: ContainerTrait, TraitItem: base.NoDef, RpititFn: base.NoDef, RpititOpaque: base.NoDef},
			{Def: cdef(110), Kind: AssocFn, Name: "next", HasSelf: true, Container: ContainerTraitImpl, TraitItem: cdef(111), RpititFn: base.NoDef, RpititOpaque: base.NoDef},
			{Def: cdef(112), Kind: AssocType, Container: ContainerTrait, TraitItem: base.NoDef, Rpitit: RpititTrait, RpititFn: cdef(113), RpititOpaque: cdef(114)},
			{Def: cdef(115), Kind: AssocConst, Name: "C", Container: ContainerInherentImpl, TraitItem: base.NoDef, RpititFn: base.NoDef, RpititOpaque: base.NoDef},
		}),
	}
	c.coroKinds = []CoroutineKind{{}, {Tag: DesugaredCoroutine, Desugaring: DesugarAsyncGen, Source: SourceFn},
		{Tag: PlainCoroutine, Movability: Movable}}
	return c
}

// encodeAll writes every corpus value through e in a fixed order.
func (c *codecCorpus) encodeAll(e *Enc) {
	for _, t := range c.tys {
		e.Ty(t)
	}
	for _, x := range c.consts {
		e.Const(x)
	}
	for _, a := range c.args {
		e.Args(a)
	}
	for _, p := range c.preds {
		e.Predicate(p)
	}
	for _, s := range c.sigs {
		e.FnSig(s)
	}
	for _, i := range c.insts {
		e.Instance(i)
	}
	e.Clauses(NewClauses(c.preds[:6]...))
	e.TyList(NewTyList(c.tys[:5]...))
	for _, g := range c.generics {
		e.Generics(g)
	}
	for _, g := range c.gpreds {
		e.GenericPredicates(g)
	}
	for _, a := range c.adts {
		e.AdtDef(a)
	}
	for _, t := range c.traits {
		e.TraitDef(t)
	}
	for _, h := range c.headers {
		e.ImplTraitHeader(h)
	}
	for _, a := range c.assocs {
		e.AssocItems(a)
	}
	for _, k := range c.coroKinds {
		e.CoroutineKind(k)
	}
	e.OptTy(nil)
	e.OptTy(c.tys[11])
	e.OptConst(nil)
	e.OptConst(c.consts[0])
	e.Visibility(VisRestricted(cdef(0)))
	e.Defaultness(Defaultness{Default: true, HasValue: true})
	e.IntrinsicDef(&IntrinsicDef{Name: "transmute", MustBeOverridden: true, ConstStableIndirect: true})
}

// decodeAll reads what encodeAll wrote, checking interned values for
// identity and re-encoding item-level values into re (which must then
// equal the original encoding).
func (c *codecCorpus) decodeAll(t testing.TB, d *Dec, re *Enc) error {
	check := func(what string, i int, ok bool) {
		if !ok {
			t.Errorf("%s %d: decoded value is not the original", what, i)
		}
	}
	for i, want := range c.tys {
		got, err := d.Ty()
		if err != nil {
			return err
		}
		check("type "+want.String(), i, got == want)
		re.Ty(got)
	}
	for i, want := range c.consts {
		got, err := d.Const()
		if err != nil {
			return err
		}
		check("const", i, got == want)
		re.Const(got)
	}
	for i, want := range c.args {
		got, err := d.Args()
		if err != nil {
			return err
		}
		check("args", i, got == want)
		re.Args(got)
	}
	for i, want := range c.preds {
		got, err := d.Predicate()
		if err != nil {
			return err
		}
		check("predicate", i, got == want)
		re.Predicate(got)
	}
	for i, want := range c.sigs {
		got, err := d.FnSig()
		if err != nil {
			return err
		}
		check("fn sig", i, got == want)
		re.FnSig(got)
	}
	for i, want := range c.insts {
		got, err := d.Instance()
		if err != nil {
			return err
		}
		check("instance", i, got == want)
		re.Instance(got)
	}
	cl, err := d.Clauses()
	if err != nil {
		return err
	}
	check("clauses", 0, cl == NewClauses(c.preds[:6]...))
	re.Clauses(cl)
	tl, err := d.TyList()
	if err != nil {
		return err
	}
	check("type list", 0, tl == NewTyList(c.tys[:5]...))
	re.TyList(tl)
	for range c.generics {
		g, err := d.Generics()
		if err != nil {
			return err
		}
		re.Generics(g)
	}
	for range c.gpreds {
		g, err := d.GenericPredicates()
		if err != nil {
			return err
		}
		re.GenericPredicates(g)
	}
	for range c.adts {
		a, err := d.AdtDef()
		if err != nil {
			return err
		}
		re.AdtDef(a)
	}
	for range c.traits {
		x, err := d.TraitDef()
		if err != nil {
			return err
		}
		re.TraitDef(x)
	}
	for range c.headers {
		x, err := d.ImplTraitHeader()
		if err != nil {
			return err
		}
		re.ImplTraitHeader(x)
	}
	for range c.assocs {
		x, err := d.AssocItems()
		if err != nil {
			return err
		}
		re.AssocItems(x)
	}
	for i, want := range c.coroKinds {
		x, err := d.CoroutineKind()
		if err != nil {
			return err
		}
		check("coroutine kind", i, x == want)
		re.CoroutineKind(x)
	}
	for i, want := range []*Ty{nil, c.tys[11]} {
		x, err := d.OptTy()
		if err != nil {
			return err
		}
		check("optional type", i, x == want)
		re.OptTy(x)
	}
	for i, want := range []*Const{nil, c.consts[0]} {
		x, err := d.OptConst()
		if err != nil {
			return err
		}
		check("optional const", i, x == want)
		re.OptConst(x)
	}
	v, err := d.Visibility()
	if err != nil {
		return err
	}
	re.Visibility(v)
	df, err := d.Defaultness()
	if err != nil {
		return err
	}
	re.Defaultness(df)
	in, err := d.IntrinsicDef()
	if err != nil {
		return err
	}
	re.IntrinsicDef(in)
	return nil
}

func TestCodecRoundtripLocal(t *testing.T) {
	c := newCodecCorpus()
	var w codec.Writer
	e := NewEnc(&w, c.hooks)
	c.encodeAll(e)
	e.Release()
	r := codec.NewReader(w.Bytes())
	d := NewDec(r, c.hooks)
	var w2 codec.Writer
	re := NewEnc(&w2, c.hooks)
	if err := c.decodeAll(t, d, re); err != nil {
		t.Fatal(err)
	}
	re.Release()
	if !r.Done() {
		t.Errorf("%d bytes left over", len(w.Bytes())-r.Pos())
	}
	d.Release()
	if !bytes.Equal(w.Bytes(), w2.Bytes()) {
		t.Errorf("re-encoding differs from the encoding (%d vs %d bytes)", len(w2.Bytes()), len(w.Bytes()))
	}
	// Each value on its own, through the one-value helpers.
	for _, ty := range c.tys {
		var w codec.Writer
		EncodeTy(&w, c.hooks, ty)
		if got, err := DecodeTy(codec.NewReader(w.Bytes()), c.hooks); err != nil || got != ty {
			t.Errorf("DecodeTy(%v) = %v, %v", ty, got, err)
		}
	}
	for _, i := range c.insts {
		var w codec.Writer
		EncodeInstance(&w, c.hooks, i)
		if got, err := DecodeInstance(codec.NewReader(w.Bytes()), c.hooks); err != nil || got != i {
			t.Errorf("DecodeInstance(%v) = %v, %v", i, got, err)
		}
	}
	for _, a := range c.args {
		var w codec.Writer
		EncodeArgs(&w, c.hooks, a)
		if got, err := DecodeArgs(codec.NewReader(w.Bytes()), c.hooks); err != nil || got != a {
			t.Errorf("DecodeArgs(%v) = %v, %v", a, got, err)
		}
	}
	for _, x := range c.consts {
		var w codec.Writer
		EncodeConst(&w, c.hooks, x)
		if got, err := DecodeConst(codec.NewReader(w.Bytes()), c.hooks); err != nil || got != x {
			t.Errorf("DecodeConst(%v) = %v, %v", x, got, err)
		}
	}
}

func TestCodecADTFields(t *testing.T) {
	c := newCodecCorpus()
	for _, a := range c.adts {
		var w codec.Writer
		e := NewEnc(&w, c.hooks)
		e.AdtDef(a)
		e.Release()
		d := NewDec(codec.NewReader(w.Bytes()), c.hooks)
		got, err := d.AdtDef()
		d.Release()
		if err != nil {
			t.Fatal(err)
		}
		if fmt.Sprintf("%+v", normalizeAdt(got)) != fmt.Sprintf("%+v", normalizeAdt(a)) {
			t.Errorf("AdtDef roundtrip:\n got %+v\nwant %+v", got, a)
		}
	}
}

func normalizeAdt(a *AdtDef) AdtDef {
	n := *a
	n.Variants = append([]VariantDef(nil), a.Variants...)
	for i := range n.Variants {
		if len(n.Variants[i].Fields) == 0 {
			n.Variants[i].Fields = nil
		}
	}
	return n
}

func TestCodecTable(t *testing.T) {
	c := newCodecCorpus()
	b := NewTableBuilder(c.hooks)
	// One record per type, in corpus order, plus one record holding
	// everything.
	var recs [][]byte
	for _, ty := range c.tys {
		var w codec.Writer
		b.Enc(&w).Ty(ty)
		recs = append(recs, bytes.Clone(w.Bytes()))
	}
	var all codec.Writer
	c.encodeAll(b.Enc(&all))
	tb := b.Bytes()
	ntys, nargs, npreds := b.Counts()
	t.Logf("table: %d bytes, %d types, %d arg lists, %d predicates; all-values record %d bytes", len(tb), ntys, nargs, npreds, all.Len())

	tab, err := OpenTable(tb, c.hooks)
	if err != nil {
		t.Fatal(err)
	}
	// Records decode in any order and concurrently.
	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := range recs {
				i := k
				if g%2 == 1 {
					i = len(recs) - 1 - k
				}
				d := tab.Dec(codec.NewReader(recs[i]))
				got, err := d.Ty()
				d.Release()
				if err != nil || got != c.tys[i] {
					t.Errorf("table record %d: got %v, %v; want %v", i, got, err, c.tys[i])
				}
			}
		}()
	}
	wg.Wait()
	r := codec.NewReader(all.Bytes())
	d := tab.Dec(r)
	var w2 codec.Writer
	b2 := NewTableBuilder(c.hooks)
	if err := c.decodeAll(t, d, b2.Enc(&w2)); err != nil {
		t.Fatal(err)
	}
	d.Release()
	if !r.Done() {
		t.Errorf("table record: bytes left over")
	}
}

// TestCodecDeterministic checks that the encoding does not depend on map
// iteration, pointer values or scheduling: encoding twice, and
// concurrently, gives the same bytes.
func TestCodecDeterministic(t *testing.T) {
	c := newCodecCorpus()
	enc := func() []byte {
		var w codec.Writer
		e := NewEnc(&w, c.hooks)
		c.encodeAll(e)
		e.Release()
		return w.Bytes()
	}
	want := enc()
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := enc(); !bytes.Equal(got, want) {
				t.Errorf("concurrent encoding differs")
			}
		}()
	}
	wg.Wait()
}

// decodeAnything runs every decoder entry point over b and reports whether
// a panic other than a recovered *codec.Error escaped.
func decodeAnything(c *codecCorpus, b []byte) {
	ops := []func(d *Dec) error{
		func(d *Dec) error { _, err := d.Ty(); return err },
		func(d *Dec) error { _, err := d.Const(); return err },
		func(d *Dec) error { _, err := d.Args(); return err },
		func(d *Dec) error { _, err := d.Predicate(); return err },
		func(d *Dec) error { _, err := d.FnSig(); return err },
		func(d *Dec) error { _, err := d.Instance(); return err },
		func(d *Dec) error { _, err := d.Clauses(); return err },
		func(d *Dec) error { _, err := d.Generics(); return err },
		func(d *Dec) error { _, err := d.GenericPredicates(); return err },
		func(d *Dec) error { _, err := d.AdtDef(); return err },
		func(d *Dec) error { _, err := d.TraitDef(); return err },
		func(d *Dec) error { _, err := d.ImplTraitHeader(); return err },
		func(d *Dec) error { _, err := d.AssocItems(); return err },
		func(d *Dec) error { _, err := d.CoroutineKind(); return err },
	}
	for _, op := range ops {
		d := NewDec(codec.NewReader(b), c.hooks)
		for range 64 {
			if op(d) != nil {
				break
			}
		}
		d.Release()
	}
	// The whole sequence.
	d := NewDec(codec.NewReader(b), c.hooks)
	var w codec.Writer
	re := NewEnc(&w, c.hooks)
	c.decodeAll(nopTB{}, d, re)
	re.Release()
	d.Release()
}

// nopTB swallows identity mismatches of corrupt decodes.
type nopTB struct{ testing.TB }

func (nopTB) Errorf(string, ...any) {}

func TestCodecCorrupt(t *testing.T) {
	c := newCodecCorpus()
	var w codec.Writer
	e := NewEnc(&w, c.hooks)
	c.encodeAll(e)
	e.Release()
	full := w.Bytes()
	// Every strict prefix fails cleanly.
	for n := range len(full) {
		d := NewDec(codec.NewReader(full[:n]), c.hooks)
		var w2 codec.Writer
		re := NewEnc(&w2, c.hooks)
		if err := c.decodeAll(nopTB{t}, d, re); err == nil {
			t.Errorf("prefix of %d/%d bytes decoded without error", n, len(full))
		}
		re.Release()
		d.Release()
	}
	// Random corruption never panics.
	rnd := rand.New(rand.NewPCG(1, 2))
	for range 3000 {
		b := bytes.Clone(full)
		for range 1 + rnd.IntN(4) {
			b[rnd.IntN(len(b))] = byte(rnd.IntN(256))
		}
		decodeAnything(c, b)
	}
	// Corrupt shared tables never panic either (cycles included).
	tb := NewTableBuilder(c.hooks)
	var rec codec.Writer
	c.encodeAll(tb.Enc(&rec))
	tbytes := tb.Bytes()
	for range 1000 {
		b := bytes.Clone(tbytes)
		for range 1 + rnd.IntN(4) {
			b[rnd.IntN(len(b))] = byte(rnd.IntN(256))
		}
		tab, err := OpenTable(b, c.hooks)
		if err != nil {
			continue
		}
		d := tab.Dec(codec.NewReader(rec.Bytes()))
		var w2 codec.Writer
		c.decodeAll(nopTB{t}, d, NewTableBuilder(c.hooks).Enc(&w2))
		d.Release()
	}
	for n := range 12 {
		if _, err := OpenTable(tbytes[:n], c.hooks); err == nil {
			t.Errorf("table header of %d bytes accepted", n)
		}
	}
}

func FuzzTyDecode(f *testing.F) {
	c := newCodecCorpus()
	var w codec.Writer
	e := NewEnc(&w, c.hooks)
	c.encodeAll(e)
	e.Release()
	f.Add(w.Bytes())
	for _, ty := range c.tys {
		var w codec.Writer
		EncodeTy(&w, c.hooks, ty)
		f.Add(w.Bytes())
	}
	f.Fuzz(func(t *testing.T, b []byte) { decodeAnything(c, b) })
}

// dphEnv maps DefIds to def-path hashes through a table, standing in for
// the session's def_path_hash.
type dphEnv map[base.DefId]uint64

func (e dphEnv) DefPathHash(d base.DefId) uint64 {
	if h, ok := e[d]; ok {
		return h
	}
	return uint64(d.Krate)<<32 | uint64(d.Index) | 1<<63
}

func TestStableHash(t *testing.T) {
	c := newCodecCorpus()
	env := dphEnv{}
	// Every distinct corpus value hashes differently.
	seen := map[[16]byte]string{}
	add := func(what string, h [16]byte) {
		if prev, ok := seen[h]; ok {
			t.Errorf("hash collision: %s and %s", prev, what)
		}
		seen[h] = what
	}
	done := map[*Ty]bool{}
	for _, ty := range c.tys {
		if !done[ty] {
			done[ty] = true
			add("type "+ty.String(), StableHashTy(env, ty))
		}
	}
	for i, a := range c.args {
		add(fmt.Sprintf("args %d", i), StableHashArgs(env, a))
	}
	for i, in := range c.insts {
		add(fmt.Sprintf("instance %d", i), StableHashInstance(env, in))
	}
	// Sensitivity to every field of an instance kind and to arguments.
	base0 := InstanceKind{Tag: InstClosureOnceShim, Def: cdef(76), Def2: cdef(80), Ty: Types.U8, Ty2: Types.U16, Index: 3, Flag: true, Reify: ReifyFnPtr}
	variants := []InstanceKind{base0}
	for i := range 8 {
		k := base0
		switch i {
		case 0:
			k.Tag = InstReifyShim
		case 1:
			k.Def = cdef(77)
		case 2:
			k.Def2 = cdef(81)
		case 3:
			k.Ty = Types.I8
		case 4:
			k.Ty2 = nil
		case 5:
			k.Index = 4
		case 6:
			k.Flag = false
		case 7:
			k.Reify = ReifyVtable
		}
		variants = append(variants, k)
	}
	for i, k := range variants {
		add(fmt.Sprintf("instance kind variant %d", i), StableHashInstance(env, Instance{Def: k, Args: NewArgsFromTys(Types.Char)}))
	}
	// Sensitivity to the def-path hash, to names and to valtree bits.
	h1 := StableHashTy(env, NewFnDef(cdef(70), GenericArgs{}))
	env2 := dphEnv{cdef(70): 12345}
	if h1 == StableHashTy(env2, NewFnDef(cdef(70), GenericArgs{})) {
		t.Errorf("hash ignores the def-path hash")
	}
	if StableHashTy(env, NewParam(5, "A")) == StableHashTy(env, NewParam(5, "B")) {
		t.Errorf("hash ignores parameter names")
	}
	if StableHashTy(env, NewArrayUsize(Types.U8, 1)) == StableHashTy(env, NewArrayUsize(Types.U8, 1<<40)) {
		t.Errorf("hash ignores array lengths")
	}

	// Session independence: two sessions number the same definitions
	// differently (here: auto traits whose DefId order is swapped); the
	// interned trait objects order their bounds differently but hash the
	// same.
	sendA, syncA := base.DefId{Krate: 3, Index: 5}, base.DefId{Krate: 3, Index: 6}
	sendB, syncB := base.DefId{Krate: 4, Index: 6}, base.DefId{Krate: 4, Index: 5}
	envAB := dphEnv{sendA: 0xAAAA, sendB: 0xAAAA, syncA: 0x5555, syncB: 0x5555}
	tyA := NewDynamic(NewExistentialPredicates(ExAutoTraitPred(sendA), ExAutoTraitPred(syncA)))
	tyB := NewDynamic(NewExistentialPredicates(ExAutoTraitPred(sendB), ExAutoTraitPred(syncB)))
	if tyA.Preds().Slice()[0].Def != sendA || tyB.Preds().Slice()[0].Def != syncB {
		t.Fatalf("test setup: bounds not in DefId order")
	}
	if StableHashTy(envAB, tyA) != StableHashTy(envAB, tyB) {
		t.Errorf("trait object hash depends on DefId order")
	}

	// Golden value: the hash is a function of the value and the def-path
	// hashes only (no process-dependent input). Changing the format
	// changes it; update it together with FormatVersion.
	golden := StableHashInstance(env, Instance{Def: Item(cdef(70)), Args: NewArgsFromTys(NewImmRef(Types.Str), NewSlice(Types.U8))})
	if got := fmt.Sprintf("%x", golden); got != goldenInstanceHash {
		t.Errorf("golden instance hash = %s, want %s", got, goldenInstanceHash)
	}
}

const goldenInstanceHash = "d86af90f9f0abfd74edee588f73335d4"

func TestSchemaHash(t *testing.T) {
	if got := fmt.Sprintf("%016x", SchemaHash()); got != goldenSchemaHash {
		t.Errorf("SchemaHash = %s, want %s: the codec's tags changed; bump FormatVersion if the encoding of existing values changed, then update this constant", got, goldenSchemaHash)
	}
}

const goldenSchemaHash = "4b87cb8428b806c2"

// TestCodecNoAllocs checks that decoding values that are already interned
// allocates nothing, in local mode and from a shared table.
func TestCodecNoAllocs(t *testing.T) {
	c := newCodecCorpus()
	var w codec.Writer
	e := NewEnc(&w, c.hooks)
	for _, ty := range c.tys {
		e.Ty(ty)
	}
	e.Release()
	r := codec.NewReader(w.Bytes())
	d := NewDec(r, c.hooks)
	allocs := testing.AllocsPerRun(100, func() {
		r.Seek(0)
		d.tys = d.tys[:0]
		d.args = d.args[:0]
		d.preds = d.preds[:0]
		for range c.tys {
			if _, err := d.Ty(); err != nil {
				t.Fatal(err)
			}
		}
	})
	d.Release()
	if allocs != 0 {
		t.Errorf("local decode of %d known types: %v allocations", len(c.tys), allocs)
	}

	tb := NewTableBuilder(c.hooks)
	var rec codec.Writer
	te := tb.Enc(&rec)
	for _, ty := range c.tys {
		te.Ty(ty)
	}
	tab, err := OpenTable(tb.Bytes(), c.hooks)
	if err != nil {
		t.Fatal(err)
	}
	r = codec.NewReader(rec.Bytes())
	d = tab.Dec(r)
	allocs = testing.AllocsPerRun(100, func() {
		r.Seek(0)
		for range c.tys {
			if _, err := d.Ty(); err != nil {
				t.Fatal(err)
			}
		}
	})
	d.Release()
	if allocs != 0 {
		t.Errorf("table decode of %d known types: %v allocations", len(c.tys), allocs)
	}
}

func BenchmarkCodec(b *testing.B) {
	c := newCodecCorpus()
	var w codec.Writer
	b.Run("EncodeTyLocal", func(b *testing.B) {
		b.ReportAllocs()
		e := NewEnc(&w, c.hooks)
		for range b.N {
			w.Reset()
			clear(e.tys)
			clear(e.args)
			clear(e.preds)
			for _, ty := range c.tys {
				e.Ty(ty)
			}
		}
		e.Release()
		b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*len(c.tys)), "ns/type")
	})
	w.Reset()
	e := NewEnc(&w, c.hooks)
	for _, ty := range c.tys {
		e.Ty(ty)
	}
	e.Release()
	b.Run("DecodeTyKnownLocal", func(b *testing.B) {
		b.ReportAllocs()
		r := codec.NewReader(w.Bytes())
		d := NewDec(r, c.hooks)
		for range b.N {
			r.Seek(0)
			d.tys, d.args, d.preds = d.tys[:0], d.args[:0], d.preds[:0]
			for range c.tys {
				d.Ty()
			}
		}
		d.Release()
		b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*len(c.tys)), "ns/type")
	})
	tb := NewTableBuilder(c.hooks)
	var rec codec.Writer
	te := tb.Enc(&rec)
	for _, ty := range c.tys {
		te.Ty(ty)
	}
	tab, _ := OpenTable(tb.Bytes(), c.hooks)
	b.Run("DecodeTyTableCached", func(b *testing.B) {
		b.ReportAllocs()
		r := codec.NewReader(rec.Bytes())
		d := tab.Dec(r)
		for range b.N {
			r.Seek(0)
			for range c.tys {
				d.Ty()
			}
		}
		d.Release()
		b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*len(c.tys)), "ns/type")
	})
	b.Run("DecodeTyTableUncached", func(b *testing.B) {
		b.ReportAllocs()
		tbytes := tb.Bytes()
		for range b.N {
			tab, _ := OpenTable(tbytes, c.hooks)
			r := codec.NewReader(rec.Bytes())
			d := tab.Dec(r)
			for range c.tys {
				d.Ty()
			}
			d.Release()
		}
		b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*len(c.tys)), "ns/type")
	})
	env := dphEnv{}
	inst := c.insts[0]
	b.Run("StableHashInstance", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			StableHashInstance(env, inst)
		}
	})
	b.Run("StableHashTyDyn", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			StableHashTy(env, c.tys[31])
		}
	})
}
