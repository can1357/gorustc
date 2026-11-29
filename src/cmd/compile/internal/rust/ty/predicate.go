package ty

import (
	"cmp"
	"slices"
	"strconv"

	"cmd/compile/internal/rust/base"
)

// TraitRef is a reference to a trait with arguments: `Args[0]: Def<Args[1..]>`
// (the self type is argument 0).
type TraitRef struct {
	Def  base.DefId
	Args GenericArgs
}

// NewTraitRef returns the trait ref def<args...>.
func NewTraitRef(def base.DefId, args ...GenericArg) TraitRef {
	return TraitRef{Def: def, Args: NewArgs(args...)}
}

// TraitRefFromAssoc returns the trait ref of trait for the arguments of one
// of its associated items (the prefix belonging to the trait's generics).
func TraitRefFromAssoc(env Env, trait base.DefId, args GenericArgs) TraitRef {
	return TraitRef{Def: trait, Args: args.Prefix(env.GenericsOf(trait).Count())}
}

// IdentityTraitRef returns `Self: Trait<P...>` with the trait's own params.
func IdentityTraitRef(env Env, trait base.DefId) TraitRef {
	return TraitRef{Def: trait, Args: IdentityArgs(env, trait)}
}

// SelfTy returns argument 0.
func (t TraitRef) SelfTy() *Ty { return t.Args.TypeAt(0) }

// WithSelfTy returns t with argument 0 replaced.
func (t TraitRef) WithSelfTy(self *Ty) TraitRef {
	s := append([]GenericArg{TypeArg(self)}, t.Args.Slice()[1:]...)
	return TraitRef{Def: t.Def, Args: NewArgs(s...)}
}

// Flags returns the flags of the arguments.
func (t TraitRef) Flags() TypeFlags { return t.Args.Flags() }

// ToPredicate returns the positive trait predicate `t`.
func (t TraitRef) ToPredicate() *Predicate {
	return NewTraitPredicate(TraitPredicate{TraitRef: t, Polarity: Positive})
}

func (t TraitRef) String() string { return PrintTraitRef(nil, t) }

// AliasTy is an alias type's kind, def and arguments (see [AliasTyKind] for
// the argument layout of each kind).
type AliasTy struct {
	Kind AliasTyKind
	Def  base.DefId
	Args GenericArgs
}

// SelfTy returns the self type of a projection or inherent alias.
func (a AliasTy) SelfTy() *Ty { return a.Args.TypeAt(0) }

// ToTy returns the alias as a type.
func (a AliasTy) ToTy() *Ty { return NewAlias(a) }

// TraitDefId returns the trait of a projection's associated type.
func (a AliasTy) TraitDefId(env ParentEnv) base.DefId {
	if a.Kind != Projection {
		base.Bugf("ty: TraitDefId of %v alias", a.Kind)
	}
	return env.Parent(a.Def)
}

// TraitRef returns the trait ref of a projection.
func (a AliasTy) TraitRef(env ProjEnv) TraitRef {
	return TraitRefFromAssoc(env, a.TraitDefId(env), a.Args)
}

// ToTerm returns the alias as an [AliasTerm].
func (a AliasTy) ToTerm() AliasTerm {
	return AliasTerm{Kind: [...]AliasTermKind{ProjectionTy, InherentTy, OpaqueTy, FreeTy}[a.Kind], Def: a.Def, Args: a.Args}
}

// ParentEnv gives access to the parent of a definition.
type ParentEnv interface {
	// Parent returns the parent of a non-root definition (rustc parent).
	Parent(def base.DefId) base.DefId
}

// ProjEnv combines [Env] and [ParentEnv].
type ProjEnv interface {
	Env
	ParentEnv
}

// AliasTermKind is the kind of an [AliasTerm]: an alias type or an alias
// const.
type AliasTermKind uint8

const (
	ProjectionTy AliasTermKind = iota
	InherentTy
	OpaqueTy
	FreeTy
	// ProjectionConst is `<T as Trait>::CONST`.
	ProjectionConst
	// InherentConst is an associated const of an inherent impl.
	InherentConst
	// FreeConst is a const item.
	FreeConst
	// AnonConst is an anonymous constant.
	AnonConst
)

// IsType reports whether the alias is a type.
func (k AliasTermKind) IsType() bool { return k <= FreeTy }

// AliasTerm is an alias type or alias constant (the left-hand side of a
// projection predicate).
type AliasTerm struct {
	Kind AliasTermKind
	Def  base.DefId
	Args GenericArgs
}

// SelfTy returns the self type of a projection.
func (a AliasTerm) SelfTy() *Ty { return a.Args.TypeAt(0) }

// WithSelfTy returns a with argument 0 replaced.
func (a AliasTerm) WithSelfTy(self *Ty) AliasTerm {
	s := append([]GenericArg{TypeArg(self)}, a.Args.Slice()[1:]...)
	return AliasTerm{Kind: a.Kind, Def: a.Def, Args: NewArgs(s...)}
}

// TraitDefId returns the trait of a projection.
func (a AliasTerm) TraitDefId(env ParentEnv) base.DefId {
	if a.Kind != ProjectionTy && a.Kind != ProjectionConst {
		base.Bugf("ty: TraitDefId of non-projection alias term")
	}
	return env.Parent(a.Def)
}

// TraitRef returns the trait ref of a projection.
func (a AliasTerm) TraitRef(env ProjEnv) TraitRef {
	return TraitRefFromAssoc(env, a.TraitDefId(env), a.Args)
}

// ToTerm returns the alias as a term: an alias type or an unevaluated
// const.
func (a AliasTerm) ToTerm() Term {
	if a.Kind.IsType() {
		return TypeTerm(a.ExpectTy().ToTy())
	}
	return ConstTerm(NewUnevaluatedConst(UnevaluatedConst{Def: a.Def, Args: a.Args}))
}

// ExpectTy converts a type alias term to an [AliasTy].
func (a AliasTerm) ExpectTy() AliasTy {
	if !a.Kind.IsType() {
		base.Bugf("ty: ExpectTy of const alias term")
	}
	return AliasTy{Kind: AliasTyKind(a.Kind), Def: a.Def, Args: a.Args}
}

// ClausePolarity is the polarity of a trait predicate.
type ClausePolarity uint8

const (
	Positive ClausePolarity = iota
	Negative
)

// Flip returns the opposite polarity.
func (p ClausePolarity) Flip() ClausePolarity { return 1 - p }

// ImplPolarity is the polarity of an impl (`impl Trait` / `impl !Trait`).
type ImplPolarity uint8

const (
	ImplPositive ImplPolarity = iota
	ImplNegative
)

// TraitPredicate is `TraitRef.SelfTy(): TraitRef` (or `!TraitRef`).
type TraitPredicate struct {
	TraitRef TraitRef
	Polarity ClausePolarity
}

// SelfTy returns the self type.
func (p TraitPredicate) SelfTy() *Ty { return p.TraitRef.SelfTy() }

// Def returns the trait.
func (p TraitPredicate) Def() base.DefId { return p.TraitRef.Def }

// ProjectionPredicate is `Alias == Term`.
type ProjectionPredicate struct {
	Alias AliasTerm
	Term  Term
}

// SelfTy returns the self type of the projection.
func (p ProjectionPredicate) SelfTy() *Ty { return p.Alias.SelfTy() }

// PredicateKind is the variant of a [Predicate]. The first five are
// clauses (may appear in where clauses and param envs).
type PredicateKind uint8

const (
	// PredTrait: `T: Trait`; see [Predicate.Trait].
	PredTrait PredicateKind = iota
	// PredProjection: `<T as Trait>::Assoc == U`; see
	// [Predicate.Projection].
	PredProjection
	// PredConstArgHasType: const argument C has type T.
	PredConstArgHasType
	// PredWellFormed: the term is well-formed.
	PredWellFormed
	// PredConstEvaluatable: the const can be evaluated.
	PredConstEvaluatable
	// PredDynCompatible: the trait is dyn-compatible.
	PredDynCompatible
	// PredSubtype: A <: B; with erased regions, A == B.
	PredSubtype
	// PredCoerce: A coerces to B (closure signature deduction).
	PredCoerce
	// PredConstEquate: two consts are equal.
	PredConstEquate
	// PredAmbiguous: always ambiguous.
	PredAmbiguous
)

// Predicate is an interned predicate (rustc Predicate; a rustc Clause is a
// Predicate whose [Predicate.IsClause] holds). Pointer equality is
// equality.
type Predicate struct {
	kind  PredicateKind
	pol   uint8 // ClausePolarity; a_is_expected for Subtype; AliasTermKind
	alias uint8
	flags TypeFlags
	id    uint32
	def   base.DefId
	args  GenericArgs
	term  Term
	ty    *Ty
	ty2   *Ty
	ct    *Const
	ct2   *Const
}

type predKey struct {
	kind  PredicateKind
	pol   uint8
	alias uint8
	def   base.DefId
	args  GenericArgs
	term  Term
	ty    *Ty
	ty2   *Ty
	ct    *Const
	ct2   *Const
}

var predTable nodeTable[predKey, *Predicate]

func mkPred(k predKey, id uint32) *Predicate {
	p := &Predicate{kind: k.kind, pol: k.pol, alias: k.alias, id: id, def: k.def, args: k.args,
		term: k.term, ty: k.ty, ty2: k.ty2, ct: k.ct, ct2: k.ct2}
	f := k.args.Flags() | k.term.Flags()
	if k.ty != nil {
		f |= k.ty.flags
	}
	if k.ty2 != nil {
		f |= k.ty2.flags
	}
	if k.ct != nil {
		f |= k.ct.flags
	}
	if k.ct2 != nil {
		f |= k.ct2.flags
	}
	p.flags = f
	return p
}

func internPred(k predKey) *Predicate {
	h := mix(uint64(k.kind)|uint64(k.pol)<<8|uint64(k.alias)<<16, uint64(k.args.ID()))
	h = hashDefId(h, k.def)
	h = mix(h, GenericArg(k.term).hash())
	if k.ty != nil {
		h = mix(h, uint64(k.ty.id))
	}
	if k.ty2 != nil {
		h = mix(h, uint64(k.ty2.id))
	}
	if k.ct != nil {
		h = mix(h, uint64(k.ct.id))
	}
	if k.ct2 != nil {
		h = mix(h, uint64(k.ct2.id))
	}
	return predTable.intern(finish(h), k, mkPred)
}

// NewTraitPredicate interns a trait predicate.
func NewTraitPredicate(p TraitPredicate) *Predicate {
	return internPred(predKey{kind: PredTrait, pol: uint8(p.Polarity), def: p.TraitRef.Def, args: p.TraitRef.Args})
}

// NewProjectionPredicate interns a projection predicate.
func NewProjectionPredicate(p ProjectionPredicate) *Predicate {
	return internPred(predKey{kind: PredProjection, alias: uint8(p.Alias.Kind), def: p.Alias.Def, args: p.Alias.Args, term: p.Term})
}

// NewConstArgHasType interns `c: t` for a const argument.
func NewConstArgHasType(c *Const, t *Ty) *Predicate {
	return internPred(predKey{kind: PredConstArgHasType, ct: c, ty: t})
}

// NewWellFormed interns a well-formedness predicate.
func NewWellFormed(t Term) *Predicate {
	return internPred(predKey{kind: PredWellFormed, term: t})
}

// NewConstEvaluatable interns a const-evaluatable predicate.
func NewConstEvaluatable(c *Const) *Predicate {
	return internPred(predKey{kind: PredConstEvaluatable, ct: c})
}

// NewDynCompatible interns a dyn-compatibility predicate for trait.
func NewDynCompatible(trait base.DefId) *Predicate {
	return internPred(predKey{kind: PredDynCompatible, def: trait})
}

// NewSubtype interns `a <: b`.
func NewSubtype(a, b *Ty, aIsExpected bool) *Predicate {
	var e uint8
	if aIsExpected {
		e = 1
	}
	return internPred(predKey{kind: PredSubtype, pol: e, ty: a, ty2: b})
}

// NewCoerce interns `a -> b` (coercion).
func NewCoerce(a, b *Ty) *Predicate {
	return internPred(predKey{kind: PredCoerce, ty: a, ty2: b})
}

// NewConstEquate interns `a == b` for consts.
func NewConstEquate(a, b *Const) *Predicate {
	return internPred(predKey{kind: PredConstEquate, ct: a, ct2: b})
}

// AmbiguousPredicate is the always-ambiguous predicate.
var AmbiguousPredicate = internPred(predKey{kind: PredAmbiguous})

// Kind returns the variant of p.
func (p *Predicate) Kind() PredicateKind { return p.kind }

// Flags returns the flags of p.
func (p *Predicate) Flags() TypeFlags { return p.flags }

// ID returns the unique interner id of p.
func (p *Predicate) ID() uint32 { return p.id }

// IsClause reports whether p may appear in where clauses and param envs.
func (p *Predicate) IsClause() bool { return p.kind <= PredConstEvaluatable }

// HasParam reports whether p contains a parameter.
func (p *Predicate) HasParam() bool { return p.flags&HasParam != 0 }

func (p *Predicate) expect(k PredicateKind) {
	if p.kind != k {
		base.Bugf("ty: expected predicate kind %d, found %v", k, p)
	}
}

// Trait returns the trait predicate of a PredTrait.
func (p *Predicate) Trait() TraitPredicate {
	p.expect(PredTrait)
	return TraitPredicate{TraitRef: TraitRef{Def: p.def, Args: p.args}, Polarity: ClausePolarity(p.pol)}
}

// AsTrait returns the trait predicate if p is one.
func (p *Predicate) AsTrait() (TraitPredicate, bool) {
	if p.kind != PredTrait {
		return TraitPredicate{}, false
	}
	return p.Trait(), true
}

// Projection returns the projection predicate of a PredProjection.
func (p *Predicate) Projection() ProjectionPredicate {
	p.expect(PredProjection)
	return ProjectionPredicate{Alias: AliasTerm{Kind: AliasTermKind(p.alias), Def: p.def, Args: p.args}, Term: p.term}
}

// AsProjection returns the projection predicate if p is one.
func (p *Predicate) AsProjection() (ProjectionPredicate, bool) {
	if p.kind != PredProjection {
		return ProjectionPredicate{}, false
	}
	return p.Projection(), true
}

// ConstArgHasType returns the const and type of a PredConstArgHasType.
func (p *Predicate) ConstArgHasType() (*Const, *Ty) {
	p.expect(PredConstArgHasType)
	return p.ct, p.ty
}

// WellFormed returns the term of a PredWellFormed.
func (p *Predicate) WellFormed() Term { p.expect(PredWellFormed); return p.term }

// ConstEvaluatable returns the const of a PredConstEvaluatable.
func (p *Predicate) ConstEvaluatable() *Const { p.expect(PredConstEvaluatable); return p.ct }

// DynCompatible returns the trait of a PredDynCompatible.
func (p *Predicate) DynCompatible() base.DefId { p.expect(PredDynCompatible); return p.def }

// Subtype returns the operands of a PredSubtype.
func (p *Predicate) Subtype() (a, b *Ty, aIsExpected bool) {
	p.expect(PredSubtype)
	return p.ty, p.ty2, p.pol == 1
}

// Coerce returns the operands of a PredCoerce.
func (p *Predicate) Coerce() (a, b *Ty) { p.expect(PredCoerce); return p.ty, p.ty2 }

// ConstEquate returns the operands of a PredConstEquate.
func (p *Predicate) ConstEquate() (a, b *Const) { p.expect(PredConstEquate); return p.ct, p.ct2 }

func (p *Predicate) String() string { return PrintPredicate(nil, p) }

// SpannedPredicate is a predicate with the span it was written at.
type SpannedPredicate struct {
	Pred *Predicate
	Span base.Span
}

// Clauses is an interned list of clauses (rustc Clauses). The zero value is
// the empty list.
type Clauses struct{ p *listData[*Predicate] }

// NewClauses interns a list of clauses, in the given order.
func NewClauses(ps ...*Predicate) Clauses {
	for _, p := range ps {
		if !p.IsClause() {
			base.Bugf("ty: NewClauses: %v is not a clause", p)
		}
	}
	return Clauses{predsTable.intern(ps)}
}

// Len returns the number of clauses.
func (c Clauses) Len() int {
	if c.p == nil {
		return 0
	}
	return len(c.p.elems)
}

// Slice returns the clauses. The slice is shared and must not be modified.
func (c Clauses) Slice() []*Predicate {
	if c.p == nil {
		return nil
	}
	return c.p.elems
}

// Flags returns the union of the flags of the clauses.
func (c Clauses) Flags() TypeFlags {
	if c.p == nil {
		return 0
	}
	return c.p.flags
}

// ID returns the interner id of the list (0 for the empty list).
func (c Clauses) ID() uint32 {
	if c.p == nil {
		return 0
	}
	return c.p.id
}

// ParamEnv is the set of where clauses in scope (rustc ParamEnv). It is a
// comparable value.
type ParamEnv struct {
	CallerBounds Clauses
}

// EmptyParamEnv is the param env without bounds (rustc ParamEnv::empty).
var EmptyParamEnv = ParamEnv{}

// NewParamEnv returns a param env with the given caller bounds.
func NewParamEnv(bounds ...*Predicate) ParamEnv { return ParamEnv{CallerBounds: NewClauses(bounds...)} }

// TypingModeKind selects how opaque types, coroutines and specializable
// items are treated during trait solving (rustc TypingMode). It is 32 bits
// wide so that TypingMode and TypingEnv have no padding: query keys built
// from them are then hashed as plain memory (much cheaper than the
// field-by-field hasher Go uses for padded structs).
type TypingModeKind uint32

const (
	// TypingCoherence: overlap checking (unused: gorustc does no
	// coherence checking; kept for completeness of trait selection code).
	TypingCoherence TypingModeKind = iota
	// TypingTypeck: type checking of a body; opaque types defined by
	// the body may be constrained; `default` associated types are not
	// projected.
	TypingTypeck
	// TypingPostTypeck: after type checking of a body (MIR building);
	// the body's opaques use their inferred hidden types.
	TypingPostTypeck
	// TypingPostAnalysis: all opaque types are revealed; specializable
	// items may be projected when fully monomorphic.
	TypingPostAnalysis
	// TypingCodegen: like PostAnalysis, and layouts may be computed for
	// everything.
	TypingCodegen
)

// TypingMode is a [TypingModeKind] plus, for Typeck/PostTypeck, the
// typeck root whose opaque types and coroutines are being defined, and the
// crate view the analysis runs in (design §5.1.2). It is comparable, so
// caches keyed by a mode or a [TypingEnv] distinguish views. An inference
// context stores its mode, so the view travels with it.
type TypingMode struct {
	Kind   TypingModeKind
	Anchor base.DefId
	// View is the set of crates whose impls the analysis may see; the zero
	// value is the whole program. Analysis modes (Typeck, PostTypeck) use
	// the view of the crate owning the body or item; Coherence,
	// PostAnalysis and Codegen use the whole program.
	View CrateView
}

// WithView returns m restricted to view v.
func (m TypingMode) WithView(v CrateView) TypingMode {
	m.View = v
	return m
}

// PostAnalysis is the typing mode used after analysis.
var PostAnalysis = TypingMode{Kind: TypingPostAnalysis, Anchor: base.NoDef}

// Codegen is the typing mode used by codegen.
var Codegen = TypingMode{Kind: TypingCodegen, Anchor: base.NoDef}

// TypeckFor returns the typing mode for type checking body (rustc
// TypingMode::analysis_in_body), in the view of body's crate.
func TypeckFor(body base.DefId) TypingMode {
	return TypingMode{Kind: TypingTypeck, Anchor: body, View: ViewOf(body)}
}

// PostTypeckFor returns the typing mode for analysing body after type
// checking (rustc TypingMode::borrowck / post_borrowck_analysis), in the
// view of body's crate.
func PostTypeckFor(body base.DefId) TypingMode {
	return TypingMode{Kind: TypingPostTypeck, Anchor: body, View: ViewOf(body)}
}

// NonBodyAnalysisFor returns the typing mode for analysing item def outside
// any body (rustc TypingMode::non_body_analysis: no opaque types may be
// defined), in the view of def's crate.
func NonBodyAnalysisFor(def base.DefId) TypingMode {
	return TypingMode{Kind: TypingTypeck, Anchor: base.NoDef, View: ViewOf(def)}
}

// TypingEnv is a typing mode with a param env (rustc TypingEnv). Its crate
// view is the mode's ([TypingEnv.View]).
type TypingEnv struct {
	Mode     TypingMode
	ParamEnv ParamEnv
}

// View returns the crate view of e.
func (e TypingEnv) View() CrateView { return e.Mode.View }

// WithView returns e restricted to view v.
func (e TypingEnv) WithView(v CrateView) TypingEnv {
	e.Mode.View = v
	return e
}

// BodyAnalysisEnv returns the typing env for type checking body with param
// env pe ([TypeckFor]).
func BodyAnalysisEnv(body base.DefId, pe ParamEnv) TypingEnv {
	return TypingEnv{Mode: TypeckFor(body), ParamEnv: pe}
}

// NonBodyAnalysisEnv returns the typing env for analysing item def outside
// bodies with param env pe ([NonBodyAnalysisFor]; rustc
// TypingEnv::non_body_analysis takes the param env from def).
func NonBodyAnalysisEnv(def base.DefId, pe ParamEnv) TypingEnv {
	return TypingEnv{Mode: NonBodyAnalysisFor(def), ParamEnv: pe}
}

// PostAnalysisEnv returns the whole-program PostAnalysis typing env with
// param env pe (rustc TypingEnv::post_analysis, given the param env).
func PostAnalysisEnv(pe ParamEnv) TypingEnv { return TypingEnv{Mode: PostAnalysis, ParamEnv: pe} }

// CodegenEnv returns the whole-program Codegen typing env with param env
// pe.
func CodegenEnv(pe ParamEnv) TypingEnv { return TypingEnv{Mode: Codegen, ParamEnv: pe} }

// CrateView is what an analysis can see of the whole-program session
// (design §5.1.2): either the whole program (the zero value) or one crate,
// which sees itself and the crates it transitively loaded
// (middle.Ctxt.CrateSees decides membership). rustc analyses a crate
// knowing only its dependency closure; impls of downstream crates must not
// take part in that crate's trait selection or method probing.
type CrateView struct {
	c uint32 // crate number + 1; 0 for the whole program
}

// WholeProgram is the view that sees every crate.
var WholeProgram CrateView

// ViewOfCrate returns the view of crate c.
func ViewOfCrate(c base.CrateNum) CrateView { return CrateView{c: uint32(c) + 1} }

// ViewOf returns the view of the crate owning def; the whole program for
// an invalid def.
func ViewOf(def base.DefId) CrateView {
	if !def.IsValid() {
		return WholeProgram
	}
	return ViewOfCrate(def.Krate)
}

// IsWholeProgram reports whether v sees every crate.
func (v CrateView) IsWholeProgram() bool { return v.c == 0 }

// Crate returns the crate of a single-crate view, false for the whole
// program.
func (v CrateView) Crate() (base.CrateNum, bool) {
	if v.c == 0 {
		return 0, false
	}
	return base.CrateNum(v.c - 1), true
}

// String formats v for debugging.
func (v CrateView) String() string {
	if c, ok := v.Crate(); ok {
		return "view(crate" + strconv.FormatUint(uint64(c), 10) + ")"
	}
	return "view(all)"
}

// FullyMonomorphized is the typing env for monomorphic code: no
// where-clauses and the Codegen typing mode, so coroutine layouts are
// available (rustc TypingEnv::fully_monomorphized).
var FullyMonomorphized = TypingEnv{Mode: Codegen}

// ExistentialPredicateKind is the variant of an [ExistentialPredicate].
type ExistentialPredicateKind uint8

const (
	// ExTrait is the principal trait, e.g. `Iterator`.
	ExTrait ExistentialPredicateKind = iota
	// ExProjection is an associated item binding, e.g. `Item = T`.
	ExProjection
	// ExAutoTrait is an auto trait, e.g. `Send`.
	ExAutoTrait
)

// ExistentialPredicate is one bound of a trait object. Args never include
// the erased self type. For ExTrait, Def is the trait; for ExProjection, Def
// is the associated item and Term its value; for ExAutoTrait, Def is the
// trait and Args is empty.
type ExistentialPredicate struct {
	Kind ExistentialPredicateKind
	Def  base.DefId
	Args GenericArgs
	Term Term
}

// ExistentialTraitRef is a trait ref without its self type.
type ExistentialTraitRef struct {
	Def  base.DefId
	Args GenericArgs
}

// ErasingSelf converts `Self: Trait<A..>` to the existential `Trait<A..>`.
func ErasingSelf(t TraitRef) ExistentialTraitRef {
	t.Args.TypeAt(0)
	return ExistentialTraitRef{Def: t.Def, Args: t.Args.Suffix(1)}
}

// WithSelfTy converts the existential trait ref to a trait ref with the
// given self type.
func (t ExistentialTraitRef) WithSelfTy(self *Ty) TraitRef {
	s := append([]GenericArg{TypeArg(self)}, t.Args.Slice()...)
	return TraitRef{Def: t.Def, Args: NewArgs(s...)}
}

// ExistentialProjection is an associated item binding of a trait object:
// `<_ as Trait<Args>>::Def<own args> == Term` without the self type.
type ExistentialProjection struct {
	Def  base.DefId
	Args GenericArgs
	Term Term
}

// ProjectionErasingSelf converts a projection predicate to an existential
// projection.
func ProjectionErasingSelf(p ProjectionPredicate) ExistentialProjection {
	p.Alias.Args.TypeAt(0)
	return ExistentialProjection{Def: p.Alias.Def, Args: p.Alias.Args.Suffix(1), Term: p.Term}
}

// WithSelfTy converts the existential projection to a projection predicate
// with the given self type.
func (p ExistentialProjection) WithSelfTy(self *Ty) ProjectionPredicate {
	s := append([]GenericArg{TypeArg(self)}, p.Args.Slice()...)
	kind := ProjectionTy
	if p.Term.Const() != nil {
		kind = ProjectionConst
	}
	return ProjectionPredicate{Alias: AliasTerm{Kind: kind, Def: p.Def, Args: NewArgs(s...)}, Term: p.Term}
}

// TraitRef returns the existential trait ref the projection belongs to.
func (p ExistentialProjection) TraitRef(env ProjEnv) ExistentialTraitRef {
	trait := env.Parent(p.Def)
	n := env.GenericsOf(trait).Count() - 1
	return ExistentialTraitRef{Def: trait, Args: p.Args.Prefix(n)}
}

// TraitPred converts a trait existential predicate.
func ExTraitPred(t ExistentialTraitRef) ExistentialPredicate {
	return ExistentialPredicate{Kind: ExTrait, Def: t.Def, Args: t.Args}
}

// ExProjectionPred converts a projection existential predicate.
func ExProjectionPred(p ExistentialProjection) ExistentialPredicate {
	return ExistentialPredicate{Kind: ExProjection, Def: p.Def, Args: p.Args, Term: p.Term}
}

// ExAutoTraitPred returns the auto trait existential predicate for trait.
func ExAutoTraitPred(trait base.DefId) ExistentialPredicate {
	return ExistentialPredicate{Kind: ExAutoTrait, Def: trait}
}

// TraitRef returns the existential trait ref of an ExTrait predicate.
func (p ExistentialPredicate) TraitRef() ExistentialTraitRef {
	if p.Kind != ExTrait {
		base.Bugf("ty: TraitRef of non-trait existential predicate")
	}
	return ExistentialTraitRef{Def: p.Def, Args: p.Args}
}

// Projection returns the existential projection of an ExProjection
// predicate.
func (p ExistentialPredicate) Projection() ExistentialProjection {
	if p.Kind != ExProjection {
		base.Bugf("ty: Projection of non-projection existential predicate")
	}
	return ExistentialProjection{Def: p.Def, Args: p.Args, Term: p.Term}
}

// WithSelfTy converts the existential predicate to a clause about self
// (rustc ExistentialPredicate::with_self_ty).
func (p ExistentialPredicate) WithSelfTy(env Env, self *Ty) *Predicate {
	switch p.Kind {
	case ExTrait:
		return p.TraitRef().WithSelfTy(self).ToPredicate()
	case ExProjection:
		return NewProjectionPredicate(p.Projection().WithSelfTy(self))
	}
	if env.GenericsOf(p.Def).Count() == 1 {
		return NewTraitRef(p.Def, TypeArg(self)).ToPredicate()
	}
	return TraitRef{Def: p.Def, Args: ExtendWithError(env, p.Def, []GenericArg{TypeArg(self)})}.ToPredicate()
}

func (p ExistentialPredicate) hash() uint64 {
	h := hashDefId(uint64(p.Kind), p.Def)
	h = mix(h, uint64(p.Args.ID()))
	return mix(h, GenericArg(p.Term).hash())
}

// compareExistential is the canonical order of existential predicates
// (rustc ExistentialPredicate::stable_cmp, with DefId order standing in for
// DefPathHash order): the principal first, then projections, then auto
// traits, each group ordered by def.
func compareExistential(a, b ExistentialPredicate) int {
	if c := cmp.Compare(a.Kind, b.Kind); c != 0 {
		return c
	}
	if a.Kind == ExTrait {
		return 0
	}
	if c := cmp.Compare(a.Def.Krate, b.Def.Krate); c != 0 {
		return c
	}
	return cmp.Compare(a.Def.Index, b.Def.Index)
}

// ExistentialPredicates is the interned, canonically ordered list of bounds
// of a trait object.
type ExistentialPredicates struct {
	p *listData[ExistentialPredicate]
}

// NewExistentialPredicates sorts eps into canonical order, removes exact
// duplicates and interns the result. At most one ExTrait predicate is
// allowed.
func NewExistentialPredicates(eps ...ExistentialPredicate) ExistentialPredicates {
	s := eps
	canonical := true
	for i := 1; i < len(s); i++ {
		if c := compareExistential(s[i-1], s[i]); c > 0 || s[i-1] == s[i] {
			canonical = false
			break
		}
	}
	if !canonical {
		var buf [8]ExistentialPredicate
		s = append(buf[:0], eps...)
		slices.SortStableFunc(s, compareExistential)
		s = slices.Compact(s)
	}
	if len(s) > 1 && s[1].Kind == ExTrait {
		base.Bugf("ty: trait object with two principal traits")
	}
	return ExistentialPredicates{epsTable.intern(s)}
}

// Slice returns the predicates. The slice is shared and must not be
// modified.
func (e ExistentialPredicates) Slice() []ExistentialPredicate {
	if e.p == nil {
		return nil
	}
	return e.p.elems
}

// Len returns the number of predicates.
func (e ExistentialPredicates) Len() int { return len(e.Slice()) }

// IsEmpty reports whether there are no predicates.
func (e ExistentialPredicates) IsEmpty() bool { return e.p == nil }

// Flags returns the union of the flags of the predicates.
func (e ExistentialPredicates) Flags() TypeFlags {
	if e.p == nil {
		return 0
	}
	return e.p.flags
}

// Principal returns the principal trait, if any.
func (e ExistentialPredicates) Principal() (ExistentialTraitRef, bool) {
	s := e.Slice()
	if len(s) > 0 && s[0].Kind == ExTrait {
		return s[0].TraitRef(), true
	}
	return ExistentialTraitRef{}, false
}

// PrincipalDefId returns the principal trait's def, if any.
func (e ExistentialPredicates) PrincipalDefId() (base.DefId, bool) {
	p, ok := e.Principal()
	return p.Def, ok
}

// ProjectionBounds returns the associated item bindings.
func (e ExistentialPredicates) ProjectionBounds() []ExistentialProjection {
	var out []ExistentialProjection
	for _, p := range e.Slice() {
		if p.Kind == ExProjection {
			out = append(out, p.Projection())
		}
	}
	return out
}

// AutoTraits returns the auto traits.
func (e ExistentialPredicates) AutoTraits() []base.DefId {
	var out []base.DefId
	for _, p := range e.Slice() {
		if p.Kind == ExAutoTrait {
			out = append(out, p.Def)
		}
	}
	return out
}
