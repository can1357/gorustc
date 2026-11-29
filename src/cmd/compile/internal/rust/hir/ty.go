package hir

import "cmd/compile/internal/rust/base"

// PathRootName is the name of the synthetic first segment of a global path
// (`::std::vec`), rustc's kw::PathRoot.
const PathRootName = "{{root}}"

// Path is a resolved path: `std::cmp::PartialEq`.
type Path struct {
	Span base.Span
	// Res is the resolution of the whole path.
	Res      Res
	Segments []*PathSegment
}

// IsGlobal reports whether the path starts with `::`.
func (p *Path) IsGlobal() bool {
	return len(p.Segments) > 0 && p.Segments[0].Ident.Name == PathRootName
}

// LastSegment returns the final segment.
func (p *Path) LastSegment() *PathSegment { return p.Segments[len(p.Segments)-1] }

// UsePath is the prefix path of a `use` item, with up to one resolution per
// namespace (absent namespaces hold ResNone).
type UsePath struct {
	Span     base.Span
	Res      PerNS[Res]
	Segments []*PathSegment
}

// PathSegment is one `::`-separated segment of a path with its generic
// arguments.
type PathSegment struct {
	Ident base.Ident
	HirId HirId
	// Res is the resolution of the path up to and including this segment
	// (Res::Err when not recorded).
	Res Res
	// InferArgs says whether to infer remaining type parameters; it applies
	// to expression and pattern paths whose segment had no explicit args.
	InferArgs bool
	// LifetimeArgsElided is set when the segment as written has no
	// lifetime arguments at all (lifetimes are erased; in an impl header
	// each lifetime parameter of the segment's target then becomes a fresh
	// lifetime parameter of the impl). Synthesized segments leave it unset.
	LifetimeArgsElided bool
	// Args is nil when the segment has no generic arguments.
	Args *GenericArgs
}

// NewPathSegment returns a segment with no generic args and InferArgs set.
func NewPathSegment(ident base.Ident, id HirId, res Res) *PathSegment {
	return &PathSegment{Ident: ident, HirId: id, Res: res, InferArgs: true}
}

// emptyGenericArgs is GenericArgs::NONE.
var emptyGenericArgs = &GenericArgs{}

// GenericArgsOf returns the segment's args, or an empty list (rustc's
// PathSegment::args).
func (s *PathSegment) GenericArgsOf() *GenericArgs {
	if s.Args == nil {
		return emptyGenericArgs
	}
	return s.Args
}

// GenericArgsParentheses records how generic args were written.
type GenericArgsParentheses uint8

const (
	// ParenNo: `Path<A, B>` (or no args).
	ParenNo GenericArgsParentheses = iota
	// ParenReturnTypeNotation: `T: Trait<method(..): Send>`.
	ParenReturnTypeNotation
	// ParenSugar: `Fn(A, B) -> C`, lowered to `Fn<(A, B), Output = C>`.
	ParenSugar
)

// GenericArgs are the generic arguments and associated item constraints of
// a path segment. Lifetime arguments are erased and do not appear.
type GenericArgs struct {
	Args          []GenericArg
	Constraints   []*AssocItemConstraint
	Parenthesized GenericArgsParentheses
	// SpanExt covers the args with their brackets; empty or dummy when there
	// were no brackets or the args were synthesized.
	SpanExt base.Span
}

// IsEmpty reports whether there are no generic arguments.
func (g *GenericArgs) IsEmpty() bool { return len(g.Args) == 0 }

// ParenSugarInputsOutput returns `(A, B)` and `C` of `Trait(A, B) -> C`.
func (g *GenericArgs) ParenSugarInputsOutput() (inputs []*Ty, output *Ty, ok bool) {
	if g.Parenthesized != ParenSugar {
		return nil, nil, false
	}
	for _, a := range g.Args {
		if t, isTy := a.(*Ty); isTy {
			if tup, isTup := t.Kind.(*TyTup); isTup {
				inputs = tup.Elems
				return inputs, g.parenSugarOutput(), true
			}
		}
	}
	base.Bugf("parenthesized generic args without a tuple of inputs")
	return nil, nil, false
}

// ParenSugarOutput returns `C` of `Trait(A, B) -> C`.
func (g *GenericArgs) ParenSugarOutput() (*Ty, bool) {
	if g.Parenthesized != ParenSugar {
		return nil, false
	}
	return g.parenSugarOutput(), true
}

func (g *GenericArgs) parenSugarOutput() *Ty {
	if len(g.Constraints) != 1 {
		base.Bugf("parenthesized generic args must have exactly one Output constraint")
	}
	t, ok := g.Constraints[0].TermTy()
	if !ok {
		base.Bugf("parenthesized generic args Output constraint is not a type")
	}
	return t
}

// HasErr reports whether an argument or constraint type is TyErr.
func (g *GenericArgs) HasErr() bool {
	for _, a := range g.Args {
		if t, ok := a.(*Ty); ok {
			if _, isErr := t.Kind.(*TyErr); isErr {
				return true
			}
		}
	}
	for _, c := range g.Constraints {
		if t, ok := c.TermTy(); ok {
			if _, isErr := t.Kind.(*TyErr); isErr {
				return true
			}
		}
	}
	return false
}

// GenericArg is a generic argument: *Ty (GenericArg::Type), *ConstArg
// (GenericArg::Const) or *InferArg (GenericArg::Infer). A `_` argument is
// always an *InferArg, never a *Ty with TyInfer or a *ConstArg with
// ConstArgInfer.
type GenericArg interface {
	isGenericArg()
}

func (*Ty) isGenericArg()       {}
func (*ConstArg) isGenericArg() {}
func (*InferArg) isGenericArg() {}

// GenericArgSpan returns the argument's span.
func GenericArgSpan(a GenericArg) base.Span {
	switch a := a.(type) {
	case *Ty:
		return a.Span
	case *ConstArg:
		return a.Span
	case *InferArg:
		return a.Span
	}
	base.Bugf("unknown generic arg %T", a)
	return base.Span{}
}

// GenericArgHirId returns the argument's HirId.
func GenericArgHirId(a GenericArg) HirId {
	switch a := a.(type) {
	case *Ty:
		return a.HirId
	case *ConstArg:
		return a.HirId
	case *InferArg:
		return a.HirId
	}
	base.Bugf("unknown generic arg %T", a)
	return HirId{}
}

// InferArgKind says what a `_` argument can be inferred to.
type InferArgKind uint8

const (
	// InferTypeOrConst is a bare `_`.
	InferTypeOrConst InferArgKind = iota
	// InferConst is `{ _ }`, which can only be a const.
	InferConst
)

// InferArg is a `_` generic argument.
type InferArg struct {
	HirId HirId
	Span  base.Span
	Kind  InferArgKind
}

// ToTy returns a TyInfer type with the same id and span.
func (a *InferArg) ToTy() *Ty { return &Ty{HirId: a.HirId, Span: a.Span, Kind: &TyInfer{}} }

// AssocItemConstraint is `A = Ty`, `A: Bound` or the `-> R` of `Fn() -> R`.
type AssocItemConstraint struct {
	HirId HirId
	Ident base.Ident
	// GenArgs are the args of a generic associated type (`A<T> = U`); nil
	// when none were written.
	GenArgs *GenericArgs
	Kind    AssocItemConstraintKind
	Span    base.Span
}

// TermTy returns the type of an `A = Ty` constraint.
func (c *AssocItemConstraint) TermTy() (*Ty, bool) {
	if eq, ok := c.Kind.(*ConstraintEquality); ok {
		t, isTy := eq.Term.(*Ty)
		return t, isTy
	}
	return nil, false
}

// TermConst returns the const of an `A = { c }` constraint.
func (c *AssocItemConstraint) TermConst() (*ConstArg, bool) {
	if eq, ok := c.Kind.(*ConstraintEquality); ok {
		ct, isCt := eq.Term.(*ConstArg)
		return ct, isCt
	}
	return nil, false
}

// AssocItemConstraintKind is *ConstraintEquality or *ConstraintBound.
type AssocItemConstraintKind interface{ isAssocItemConstraintKind() }

// ConstraintEquality is `A = term`.
type ConstraintEquality struct{ Term Term }

// ConstraintBound is `A: Bounds`.
type ConstraintBound struct{ Bounds []*PolyTraitRef }

func (*ConstraintEquality) isAssocItemConstraintKind() {}
func (*ConstraintBound) isAssocItemConstraintKind()    {}

// Term is the right-hand side of an equality constraint: *Ty or *ConstArg.
type Term interface{ isTerm() }

func (*Ty) isTerm()       {}
func (*ConstArg) isTerm() {}

// Ty is a type as written.
type Ty struct {
	HirId HirId
	Span  base.Span
	Kind  TyKind
}

// TyKind is one of the Ty* variant types, or *FnPtrTy, *UnsafeBinderTy,
// *OpaqueTy.
type TyKind interface{ isTyKind() }

// TySlice is `[T]`.
type TySlice struct{ Elem *Ty }

// TyArray is `[T; N]`.
type TyArray struct {
	Elem *Ty
	Len  *ConstArg
}

// TyPtr is `*const T` / `*mut T`.
type TyPtr struct {
	Elem  *Ty
	Mutbl Mutability
}

// TyRef is `&T` / `&mut T` (the lifetime is erased).
type TyRef struct {
	Elem  *Ty
	Mutbl Mutability
	// Lifetime is the reference's lifetime as written (HIR has no
	// lifetime nodes; typeck needs it for region-sensitive choices).
	Lifetime RefLifetime
}

// RefLtKind says how the lifetime of a reference type was written.
type RefLtKind uint8

const (
	// RefLtElided is `&T`.
	RefLtElided RefLtKind = iota
	// RefLtUnderscore is `&'_ T`.
	RefLtUnderscore
	// RefLtStatic is `&'static T`.
	RefLtStatic
	// RefLtNamed is `&'a T`; lifetime parameters have no DefIds, so the
	// parameter is identified by name (resolved against the innermost
	// `for<..>` binder or the item's generics, as lifetimes are hygienic
	// only by name here).
	RefLtNamed
)

// RefLifetime is the lifetime of a reference type.
type RefLifetime struct {
	Kind RefLtKind
	// Name is the lifetime's name (with the quote) for RefLtNamed.
	Name base.Ident
}

// FnPtrTy is a function pointer type `unsafe extern "C" fn(A) -> B`
// (TyKind::FnPtr). The `for<'a>` binder is erased.
type FnPtrTy struct {
	Safety Safety
	Abi    ExternAbi
	Decl   *FnDecl
	// ParamIdents has one entry per input; nil where no name was written.
	ParamIdents []*base.Ident
}

// UnsafeBinderTy is `unsafe<'a> T` (TyKind::UnsafeBinder); the binder
// itself is erased.
type UnsafeBinderTy struct{ Inner *Ty }

// TyNever is `!`.
type TyNever struct{}

// TyTup is `(A, B)`; `()` has no elements.
type TyTup struct{ Elems []*Ty }

// TyPath is a path to a type or an associated type.
type TyPath struct{ QPath QPath }

// TyTraitAscription is `impl Trait` in a local binding.
type TyTraitAscription struct{ Bounds []*PolyTraitRef }

// TyTraitObject is `dyn A + B` (the lifetime bound is erased).
type TyTraitObject struct {
	Bounds []*PolyTraitRef
	Syntax TraitObjectSyntax
}

// TyErr is a type that failed to lower.
type TyErr struct{}

// TyPattern is a pattern type `pattern_type!(T is pat)` (TyKind::Pat).
type TyPattern struct {
	Base *Ty
	Pat  *TyPat
}

// TyFieldOf is `field_of!(T, field)` or `field_of!(Enum, Variant.field)`.
type TyFieldOf struct {
	Base    *Ty
	Variant *base.Ident // nil if absent
	Field   base.Ident
}

// TyView is a view type `T.{ a, b }`.
type TyView struct {
	Base   *Ty
	Fields []base.Ident
}

// TyInfer is `_` in a type position other than a generic argument.
type TyInfer struct{}

func (*TySlice) isTyKind()           {}
func (*TyArray) isTyKind()           {}
func (*TyPtr) isTyKind()             {}
func (*TyRef) isTyKind()             {}
func (*FnPtrTy) isTyKind()           {}
func (*UnsafeBinderTy) isTyKind()    {}
func (*TyNever) isTyKind()           {}
func (*TyTup) isTyKind()             {}
func (*TyPath) isTyKind()            {}
func (*OpaqueTy) isTyKind()          {}
func (*TyTraitAscription) isTyKind() {}
func (*TyTraitObject) isTyKind()     {}
func (*TyErr) isTyKind()             {}
func (*TyPattern) isTyKind()         {}
func (*TyFieldOf) isTyKind()         {}
func (*TyView) isTyKind()            {}
func (*TyInfer) isTyKind()           {}

// IsInfer reports whether t is `_`.
func (t *Ty) IsInfer() bool {
	_, ok := t.Kind.(*TyInfer)
	return ok
}

// PeelRefs strips `&` / `&mut` layers.
func (t *Ty) PeelRefs() *Ty {
	for {
		r, ok := t.Kind.(*TyRef)
		if !ok {
			return t
		}
		t = r.Elem
	}
}

// AsGenericParam returns the parameter (or trait for `Self` in a trait)
// that a single-segment unqualified path type names.
func (t *Ty) AsGenericParam() (base.DefId, base.Ident, bool) {
	p, ok := t.Kind.(*TyPath)
	if !ok {
		return base.NoDef, base.Ident{}, false
	}
	r, ok := p.QPath.(*QPathResolved)
	if !ok || r.QSelf != nil || len(r.Path.Segments) != 1 {
		return base.NoDef, base.Ident{}, false
	}
	switch res := r.Path.Res; {
	case res.IsDef(base.DefTyParam), res.Kind == ResSelfTyParam:
		return res.DefId, r.Path.Segments[0].Ident, true
	}
	return base.NoDef, base.Ident{}, false
}

// IsSuggestableInferTy reports whether t contains `_` placeholders (used by
// collect to decide whether an item signature mentions `_`).
func (t *Ty) IsSuggestableInferTy() bool {
	argsHaveInfer := func(args []GenericArg) bool {
		for _, a := range args {
			switch a := a.(type) {
			case *Ty:
				if a.IsSuggestableInferTy() {
					return true
				}
			case *InferArg:
				return true
			}
		}
		return false
	}
	switch k := t.Kind.(type) {
	case *TyInfer:
		return true
	case *TySlice:
		return k.Elem.IsSuggestableInferTy()
	case *TyArray:
		_, lenInfer := k.Len.Kind.(*ConstArgInfer)
		return k.Elem.IsSuggestableInferTy() || lenInfer
	case *TyTup:
		for _, e := range k.Elems {
			if e.IsSuggestableInferTy() {
				return true
			}
		}
	case *TyPtr:
		return k.Elem.IsSuggestableInferTy()
	case *TyRef:
		return k.Elem.IsSuggestableInferTy()
	case *TyPath:
		switch q := k.QPath.(type) {
		case *QPathTypeRelative:
			return q.QSelf.IsSuggestableInferTy() || argsHaveInfer(q.Segment.GenericArgsOf().Args)
		case *QPathResolved:
			if q.QSelf != nil && q.QSelf.IsSuggestableInferTy() {
				return true
			}
			for _, s := range q.Path.Segments {
				if argsHaveInfer(s.GenericArgsOf().Args) {
					return true
				}
			}
		}
	}
	return false
}

// QPath is an optionally qualified path: *QPathResolved or
// *QPathTypeRelative.
type QPath interface {
	isQPath()
	// Span returns the span of the whole qualified path.
	Span() base.Span
	// QSelfSpan returns the span of the qself type (`()` in
	// `<() as Trait>::method`), or the path span for unqualified paths.
	QSelfSpan() base.Span
	// LastSegmentSpan returns the span of the final segment's identifier.
	LastSegmentSpan() base.Span
}

// QPathResolved is a path resolved during name resolution, optionally
// qualified with a self type: `Clone::clone` (QSelf nil) or
// `<Vec<T> as Clone>::clone`.
type QPathResolved struct {
	QSelf *Ty
	Path  *Path
}

// QPathTypeRelative is a path resolved by type checking: `<T>::default`,
// `Vec::new` (as `<Vec>::new`), `T::X::Y` (as `<<T>::X>::Y`).
type QPathTypeRelative struct {
	QSelf   *Ty
	Segment *PathSegment
}

func (*QPathResolved) isQPath()     {}
func (*QPathTypeRelative) isQPath() {}

func (q *QPathResolved) Span() base.Span     { return q.Path.Span }
func (q *QPathTypeRelative) Span() base.Span { return q.QSelf.Span.To(q.Segment.Ident.Span) }

func (q *QPathResolved) QSelfSpan() base.Span     { return q.Path.Span }
func (q *QPathTypeRelative) QSelfSpan() base.Span { return q.QSelf.Span }

func (q *QPathResolved) LastSegmentSpan() base.Span { return q.Path.LastSegment().Ident.Span }
func (q *QPathTypeRelative) LastSegmentSpan() base.Span {
	return q.Segment.Ident.Span
}

// ConstArg is a constant in the type system (array lengths, const generic
// arguments, repeat counts).
type ConstArg struct {
	HirId HirId
	Kind  ConstArgKind
	Span  base.Span
}

// ConstArgKind is one of the ConstArg* variant types.
type ConstArgKind interface{ isConstArgKind() }

// ConstArgPath is a bare path, currently only to a const parameter.
type ConstArgPath struct{ QPath QPath }

// ConstArgAnon is an arbitrary expression in an anonymous constant.
type ConstArgAnon struct{ Anon *AnonConst }

// ConstArgInfer is `_` where only a const can appear (array length).
type ConstArgInfer struct{}

// ConstArgError is a const argument that failed to lower.
type ConstArgError struct{}

// ConstArgTup is a tuple const argument (min_generic_const_args).
type ConstArgTup struct{ Elems []*ConstArg }

// ConstArgStruct is a struct const argument (min_generic_const_args).
type ConstArgStruct struct {
	QPath  QPath
	Fields []*ConstArgExprField
}

// ConstArgTupleCall is a tuple-constructor const argument
// (min_generic_const_args).
type ConstArgTupleCall struct {
	QPath QPath
	Args  []*ConstArg
}

// ConstArgArray is an array const argument (min_generic_const_args).
type ConstArgArray struct {
	Span  base.Span
	Elems []*ConstArg
}

// ConstArgLiteral is a literal const argument (min_generic_const_args).
type ConstArgLiteral struct {
	Lit     Lit
	Negated bool
}

func (*ConstArgPath) isConstArgKind()      {}
func (*ConstArgAnon) isConstArgKind()      {}
func (*ConstArgInfer) isConstArgKind()     {}
func (*ConstArgError) isConstArgKind()     {}
func (*ConstArgTup) isConstArgKind()       {}
func (*ConstArgStruct) isConstArgKind()    {}
func (*ConstArgTupleCall) isConstArgKind() {}
func (*ConstArgArray) isConstArgKind()     {}
func (*ConstArgLiteral) isConstArgKind()   {}

// AnonConstHirId returns the HirId of the anon const of a ConstArgAnon.
func (c *ConstArg) AnonConstHirId() (HirId, bool) {
	if a, ok := c.Kind.(*ConstArgAnon); ok {
		return a.Anon.HirId, true
	}
	return HirId{}, false
}

// IsInfer reports whether c is `_`.
func (c *ConstArg) IsInfer() bool {
	_, ok := c.Kind.(*ConstArgInfer)
	return ok
}

// ConstArgExprField is a field initializer of a ConstArgStruct.
type ConstArgExprField struct {
	HirId HirId
	Span  base.Span
	Field base.Ident
	Expr  *ConstArg
}

// AnonConst is a constant expression that needs its own DefId: array
// lengths, repeat counts, enum discriminants, const-param defaults.
type AnonConst struct {
	HirId HirId
	DefId base.DefId
	Body  BodyId
	Span  base.Span
}

// ConstBlock is an inline `const { ... }` (also an ExprKind and the operand
// of InlineAsmConst).
type ConstBlock struct {
	HirId HirId
	DefId base.DefId
	Body  BodyId
}

// ConstItemRhs is the value of a const item: a body, or a const argument
// used directly (Direct non-nil; min_generic_const_args `type const`s).
type ConstItemRhs struct {
	Body   BodyId
	Direct *ConstArg
}

// IsBody reports whether the rhs is a body.
func (c *ConstItemRhs) IsBody() bool { return c.Direct == nil }

// HirId returns the id of the body value or of the direct const arg.
func (c *ConstItemRhs) HirId() HirId {
	if c.Direct != nil {
		return c.Direct.HirId
	}
	return c.Body.HirId
}

// TyPat is the pattern of a pattern type.
type TyPat struct {
	HirId HirId
	Kind  TyPatKind
	Span  base.Span
}

// TyPatKind is one of the TyPat* variant types.
type TyPatKind interface{ isTyPatKind() }

// TyPatRange is `start..=end` (both ends present after lowering).
type TyPatRange struct{ Start, End *ConstArg }

// TyPatNotNull is `!null`.
type TyPatNotNull struct{}

// TyPatOr is `p | q`.
type TyPatOr struct{ Pats []*TyPat }

// TyPatErr is a malformed pattern.
type TyPatErr struct{}

func (*TyPatRange) isTyPatKind()   {}
func (*TyPatNotNull) isTyPatKind() {}
func (*TyPatOr) isTyPatKind()      {}
func (*TyPatErr) isTyPatKind()     {}

// RpitContext says whether an RPIT is in a trait or a trait impl.
type RpitContext uint8

const (
	RpitNone RpitContext = iota
	RpitTrait
	RpitTraitImpl
)

// OpaqueTyOriginKind is the variant of an OpaqueTyOrigin.
type OpaqueTyOriginKind uint8

const (
	// OriginFnReturn: `-> impl Trait`.
	OriginFnReturn OpaqueTyOriginKind = iota
	// OriginAsyncFn: the future of an `async fn`.
	OriginAsyncFn
	// OriginTyAlias: `type Foo = impl Trait;`.
	OriginTyAlias
)

// OpaqueTyOrigin says where an opaque type came from.
type OpaqueTyOrigin struct {
	Kind OpaqueTyOriginKind
	// Parent is the defining function or type alias.
	Parent base.DefId
	// InTraitOrImpl is set for FnReturn/AsyncFn in traits and trait impls.
	InTraitOrImpl RpitContext
	// InAssocTy is set for TyAlias origins that are associated types.
	InAssocTy bool
}

// OpaqueTy is an `impl Trait` type (TyKind::OpaqueDef). Precise-capturing
// `use<..>` bounds and lifetime bounds are erased.
type OpaqueTy struct {
	HirId  HirId
	DefId  base.DefId
	Bounds []*PolyTraitRef
	Origin OpaqueTyOrigin
	Span   base.Span
}

// TraitRef is a reference to a trait in a bound or impl header.
type TraitRef struct {
	Path *Path
	// HirRefId is the node id of the trait reference itself.
	HirRefId HirId
}

// TraitDefId returns the trait (or trait alias) referred to; false for
// Res::Err. It panics for other resolutions.
func (t *TraitRef) TraitDefId() (base.DefId, bool) {
	switch r := t.Path.Res; {
	case r.IsDef(base.DefTrait), r.IsDef(base.DefTraitAlias):
		return r.DefId, true
	case r.Kind == ResErr:
		return base.NoDef, false
	}
	base.Bugf("%v did not resolve to a trait or trait alias", t.Path.Res)
	return base.NoDef, false
}

// PolyTraitRef is a trait bound `?Sized`, `const Tr<T>`. It is the only
// kind of GenericBound: outlives bounds and `use<..>` are erased, and so is
// the `for<'a>` binder.
type PolyTraitRef struct {
	Modifiers TraitBoundModifiers
	TraitRef  *TraitRef
	Span      base.Span
}

// GenericParam is a type or const parameter (lifetime parameters are
// erased).
type GenericParam struct {
	HirId HirId
	DefId base.DefId
	Name  base.Ident
	Span  base.Span
	// PureWrtDrop is set by `#[may_dangle]`.
	PureWrtDrop bool
	Kind        GenericParamKind
	// ColonSpan is the span of `:` before inline bounds, dummy if none.
	ColonSpan base.Span
}

// IsImplTrait reports whether p is a synthetic parameter for an
// argument-position `impl Trait`.
func (p *GenericParam) IsImplTrait() bool {
	t, ok := p.Kind.(*GenericParamType)
	return ok && t.Synthetic
}

// GenericParamKind is *GenericParamType or *GenericParamConst.
type GenericParamKind interface{ isGenericParamKind() }

// GenericParamType is a type parameter.
type GenericParamType struct {
	Default *Ty
	// Synthetic marks parameters created for `impl Trait` arguments.
	Synthetic bool
}

// GenericParamConst is a const parameter.
type GenericParamConst struct {
	Ty      *Ty
	Default *ConstArg
	// HasArgPos/ArgPos give the position in the function's argument list
	// for `#[rustc_legacy_const_generics]`.
	HasArgPos bool
	ArgPos    uint16
}

func (*GenericParamType) isGenericParamKind()  {}
func (*GenericParamConst) isGenericParamKind() {}

// Generics are the generic parameters and where-clauses of an item.
type Generics struct {
	Params     []*GenericParam
	Predicates []*WherePredicate
	// HasWhereClausePredicates is set when a `where` clause has predicates.
	HasWhereClausePredicates bool
	WhereClauseSpan          base.Span
	Span                     base.Span
	// EarlyBoundLifetimes is the number of the item's own early-bound
	// lifetime parameters, which this HIR does not represent (rustc's
	// generics_of lists them before the type and const parameters). For
	// fns, a lifetime is late-bound unless it appears in a bound or is
	// unconstrained by the inputs yet captured by the output (rustc's
	// is_late_bound_map); every lifetime of other items is early-bound,
	// including an impl header's elided ones (`impl T for &U`).
	EarlyBoundLifetimes int
}

// EmptyGenerics is the shared empty Generics; it must not be modified.
var EmptyGenerics = &Generics{}

// GetNamed returns the parameter called name.
func (g *Generics) GetNamed(name string) *GenericParam {
	for _, p := range g.Params {
		if p.Name.Name == name {
			return p
		}
	}
	return nil
}

// BoundsForParam returns the predicates whose bounded type is the parameter
// param.
func (g *Generics) BoundsForParam(param base.DefId) []*WherePredicate {
	var out []*WherePredicate
	for _, p := range g.Predicates {
		if p.IsParamBound(param) {
			out = append(out, p)
		}
	}
	return out
}

// PredicateOrigin says where a predicate was written.
type PredicateOrigin uint8

const (
	OriginWhereClause PredicateOrigin = iota
	OriginGenericParam
	OriginImplTrait
)

// WherePredicate is a bound predicate `Ty: Bounds` from a where clause,
// inline parameter bounds or an `impl Trait` argument. rustc's
// WherePredicateKind is flattened because region predicates are erased; a
// predicate whose bounds were all lifetimes does not exist.
type WherePredicate struct {
	HirId     HirId
	Span      base.Span
	Origin    PredicateOrigin
	BoundedTy *Ty
	Bounds    []*PolyTraitRef
	// HasLifetimeBounds is set when the written bounds included lifetimes
	// (erased from Bounds): `T: 'a` has empty Bounds but is an outlives
	// predicate, not a bare well-formedness one like `T:`.
	HasLifetimeBounds bool
}

// InWhereClause reports whether the predicate was written in a where clause.
func (p *WherePredicate) InWhereClause() bool { return p.Origin == OriginWhereClause }

// IsParamBound reports whether the bounded type is the parameter param.
func (p *WherePredicate) IsParamBound(param base.DefId) bool {
	id, _, ok := p.BoundedTy.AsGenericParam()
	return ok && id == param
}

// ImplicitSelfKind is the kind of `self` parameter a function has.
type ImplicitSelfKind uint8

const (
	// ImplicitSelfNone: no self, or `self: X`.
	ImplicitSelfNone ImplicitSelfKind = iota
	// ImplicitSelfImm: `self`.
	ImplicitSelfImm
	// ImplicitSelfMut: `mut self`.
	ImplicitSelfMut
	// ImplicitSelfRefImm: `&self`.
	ImplicitSelfRefImm
	// ImplicitSelfRefMut: `&mut self`.
	ImplicitSelfRefMut
)

// HasImplicitSelf reports whether k is not None.
func (k ImplicitSelfKind) HasImplicitSelf() bool { return k != ImplicitSelfNone }

// FnRetTy is a function's return type; Ty nil means none was written
// (DefaultReturn), with DefaultSpan where it would go.
type FnRetTy struct {
	Ty          *Ty
	DefaultSpan base.Span
}

// Span returns the return type's span.
func (r FnRetTy) Span() base.Span {
	if r.Ty != nil {
		return r.Ty.Span
	}
	return r.DefaultSpan
}

// FnDecl is the signature part of a function declaration. Parameter
// patterns live in the body.
type FnDecl struct {
	Inputs       []*Ty
	Output       FnRetTy
	ImplicitSelf ImplicitSelfKind
	CVariadic    bool
	// Splatted is the index of the splatted argument, or -1.
	Splatted int
}

// FnHeader holds the qualifiers of a function.
type FnHeader struct {
	Safety    HeaderSafety
	Constness Constness
	Asyncness IsAsync
	Abi       ExternAbi
}

// IsAsync reports whether the function is `async`.
func (h *FnHeader) IsAsync() bool { return h.Asyncness.Async }

// SafetyOf returns the type-system safety (safe target-feature functions
// count as unsafe).
func (h *FnHeader) SafetyOf() Safety {
	if h.Safety.SafeTargetFeatures {
		return Unsafe
	}
	return h.Safety.Safety
}

// IsUnsafe reports whether the type system treats the fn as unsafe.
func (h *FnHeader) IsUnsafe() bool { return h.SafetyOf() == Unsafe }

// FnSig is a function signature in a trait, impl or free function.
type FnSig struct {
	Header FnHeader
	Decl   *FnDecl
	Span   base.Span
}
