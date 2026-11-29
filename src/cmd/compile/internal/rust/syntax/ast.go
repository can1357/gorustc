package syntax

import (
	"cmd/compile/internal/rust/base"
)

// This file and the other ast*.go files port rustc_ast::ast.
//
// Shape conventions:
//   - A rustc enum with payloads becomes a Go interface (ExprKind, PatKind,
//     TyKind, StmtKind, ItemKind, ...) implemented by pointer-to-struct
//     variants. A variant whose payload is a single struct that rustc names
//     on its own (MacCall, Fn, Closure, ForLoop, Impl, ...) uses that struct
//     directly; every other variant is a struct named <Category><Variant>
//     (ExprCall, PatTuple, TyRef, ItemStruct, ...). Each interface's doc
//     comment lists its implementations.
//   - Small rustc enums that carry at most a span become flat structs with
//     a Kind field (Safety, Defaultness, Visibility, ...).
//   - Every node rustc gives a NodeId has `ID NodeId` and usually a Span.
//     Attribute targets have `Attrs []*Attribute`; nodes that can be the
//     input of an attribute or derive macro also have `Tokens TokenStream`:
//     the contiguous token trees they were parsed from, outer attributes
//     included (filled by the parser; for expressions only when they have
//     outer attributes).
//   - Option<Ident> is a base.Ident whose Name is "" when absent; other
//     options are nil pointers or an OptSpan.
//   - Error-recovery variants (ExprKind::Err, Dummy, Recovered, ...) are not
//     represented: the frontend stops at the first error.

// NodeId identifies an AST node. Ids are assigned by the macro expander /
// resolver; the parser leaves them as DummyNodeId.
type NodeId uint32

const (
	// DummyNodeId is the id of a node that has not been assigned one.
	DummyNodeId NodeId = 0
	// CrateNodeId is the id of the crate root.
	CrateNodeId NodeId = 1
)

// OptSpan is an optional span (rustc's Option<Span>).
type OptSpan struct {
	Span base.Span
	Ok   bool
}

// SomeSpan returns a present OptSpan.
func SomeSpan(sp base.Span) OptSpan { return OptSpan{Span: sp, Ok: true} }

// Mutability is `mut` or not.
type Mutability uint8

const (
	MutNot Mutability = iota
	MutMut
)

// PrefixStr returns "" or "mut ".
func (m Mutability) PrefixStr() string {
	if m == MutMut {
		return "mut "
	}
	return ""
}

// PtrStr returns "const" or "mut", as in raw pointer types.
func (m Mutability) PtrStr() string {
	if m == MutMut {
		return "mut"
	}
	return "const"
}

// Movability says whether a coroutine is `static` (immovable).
type Movability uint8

const (
	Movable Movability = iota
	Static
)

// Pinnedness says whether a reference is a pinned reference (`&pin`).
type Pinnedness uint8

const (
	PinNot Pinnedness = iota
	Pinned
)

// IntTy is a signed integer type.
type IntTy uint8

const (
	Isize IntTy = iota
	I8
	I16
	I32
	I64
	I128
)

var intTyNames = [...]string{"isize", "i8", "i16", "i32", "i64", "i128"}

// Name returns the type name, e.g. "i32".
func (t IntTy) Name() string { return intTyNames[t] }

// UintTy is an unsigned integer type.
type UintTy uint8

const (
	Usize UintTy = iota
	U8
	U16
	U32
	U64
	U128
)

var uintTyNames = [...]string{"usize", "u8", "u16", "u32", "u64", "u128"}

// Name returns the type name, e.g. "u8".
func (t UintTy) Name() string { return uintTyNames[t] }

// FloatTy is a floating point type.
type FloatTy uint8

const (
	F16 FloatTy = iota
	F32
	F64
	F128
)

var floatTyNames = [...]string{"f16", "f32", "f64", "f128"}

// Name returns the type name, e.g. "f64".
func (t FloatTy) Name() string { return floatTyNames[t] }

// Label is a loop/block label such as `'outer`.
type Label struct {
	Ident base.Ident
}

// Lifetime is a lifetime use such as `'a` in `&'a T`.
// It implements GenericArg, AngleBracketedArg, GenericBound and
// PreciseCapturingArg.
type Lifetime struct {
	ID    NodeId
	Ident base.Ident
}

// Path is a (possibly global) path such as `std::cmp::PartialEq`. Global
// paths start with a segment named KwPathRoot.
type Path struct {
	Span     base.Span
	Segments []PathSegment
}

// PathFromIdent returns a one-segment path.
func PathFromIdent(id base.Ident) Path {
	return Path{Span: id.Span, Segments: []PathSegment{{Ident: id}}}
}

// IsGlobal reports whether p starts with `::`.
func (p *Path) IsGlobal() bool {
	return len(p.Segments) > 0 && p.Segments[0].Ident.Name == KwPathRoot
}

// IsSingleArglessIdent reports whether p is a single segment without
// generic args.
func (p *Path) IsSingleArglessIdent() bool {
	return len(p.Segments) == 1 && p.Segments[0].Args == nil
}

// Is reports whether p is the single arg-less segment name (rustc's
// `path == sym`).
func (p *Path) Is(name string) bool {
	return p.IsSingleArglessIdent() && p.Segments[0].Ident.Name == name
}

// Matches reports whether p's segments are arg-less and named names.
func (p *Path) Matches(names ...string) bool {
	if len(p.Segments) != len(names) {
		return false
	}
	for i := range p.Segments {
		if p.Segments[i].Args != nil || p.Segments[i].Ident.Name != names[i] {
			return false
		}
	}
	return true
}

// PathSegment is one `::`-separated part of a path with its optional
// generic arguments (nil when none were written; `Foo<>` has empty args).
type PathSegment struct {
	Ident base.Ident
	ID    NodeId
	Args  GenericArgs
}

// PathRootSegment returns the `{{root}}` segment that starts global paths.
func PathRootSegment(sp base.Span) PathSegment {
	return PathSegment{Ident: base.Ident{Name: KwPathRoot, Span: sp}}
}

// Span returns the span of the segment including its arguments.
func (s *PathSegment) Span() base.Span {
	if s.Args != nil {
		return s.Ident.Span.To(s.Args.ArgsSpan())
	}
	return s.Ident.Span
}

// GenericArgs are the generic arguments of a path segment.
// Implementations: *AngleBracketedArgs, *ParenthesizedArgs,
// *ParenthesizedElidedArgs.
type GenericArgs interface {
	ArgsSpan() base.Span
	genericArgs()
}

// AngleBracketedArgs is `<'a, A, B = C>`.
type AngleBracketedArgs struct {
	Span base.Span
	Args []AngleBracketedArg
}

// ParenthesizedArgs is `(A, B) -> C` as in `Fn(A, B) -> C`.
type ParenthesizedArgs struct {
	Span       base.Span
	Inputs     []*Param
	InputsSpan base.Span
	Output     FnRetTy
}

// ParenthesizedElidedArgs is `(..)` in return type notation.
type ParenthesizedElidedArgs struct {
	Span base.Span
}

func (a *AngleBracketedArgs) ArgsSpan() base.Span      { return a.Span }
func (a *ParenthesizedArgs) ArgsSpan() base.Span       { return a.Span }
func (a *ParenthesizedElidedArgs) ArgsSpan() base.Span { return a.Span }
func (*AngleBracketedArgs) genericArgs()               {}
func (*ParenthesizedArgs) genericArgs()                {}
func (*ParenthesizedElidedArgs) genericArgs()          {}

// AsAngleBracketedArgs converts `(A, B)` into the equivalent `<A, B>`.
func (a *ParenthesizedArgs) AsAngleBracketedArgs() *AngleBracketedArgs {
	args := make([]AngleBracketedArg, len(a.Inputs))
	for i, p := range a.Inputs {
		args[i] = p.Ty
	}
	return &AngleBracketedArgs{Span: a.InputsSpan, Args: args}
}

// AngleBracketedArg is a generic argument or an associated item
// constraint. Implementations: *Lifetime, *Ty, *AnonConst,
// *AssocItemConstraint.
type AngleBracketedArg interface {
	ArgSpan() base.Span
	angleArg()
}

// GenericArg is a generic argument. Implementations: *Lifetime, *Ty,
// *AnonConst.
type GenericArg interface {
	AngleBracketedArg
	genericArg()
}

func (l *Lifetime) ArgSpan() base.Span            { return l.Ident.Span }
func (t *Ty) ArgSpan() base.Span                  { return t.Span }
func (c *AnonConst) ArgSpan() base.Span           { return c.Value.Span }
func (c *AssocItemConstraint) ArgSpan() base.Span { return c.Span }
func (*Lifetime) angleArg()                       {}
func (*Ty) angleArg()                             {}
func (*AnonConst) angleArg()                      {}
func (*AssocItemConstraint) angleArg()            {}
func (*Lifetime) genericArg()                     {}
func (*Ty) genericArg()                           {}
func (*AnonConst) genericArg()                    {}

// AssocItemConstraint is `Item = T` or `Item: Bound` in generic args, with
// optional generic args on the associated item (`Item<'a> = T`).
type AssocItemConstraint struct {
	ID      NodeId
	Ident   base.Ident
	GenArgs GenericArgs // nil when absent
	Kind    AssocItemConstraintKind
	Span    base.Span
}

// AssocItemConstraintKind is the right-hand side of an associated item
// constraint. Implementations: *AssocConstraintEquality,
// *AssocConstraintBound.
type AssocItemConstraintKind interface{ assocConstraintKind() }

// AssocConstraintEquality is `= Term`.
type AssocConstraintEquality struct {
	Term Term
}

// AssocConstraintBound is `: Bounds`.
type AssocConstraintBound struct {
	Bounds []GenericBound
}

func (*AssocConstraintEquality) assocConstraintKind() {}
func (*AssocConstraintBound) assocConstraintKind()    {}

// Term is the right-hand side of an equality constraint.
// Implementations: *Ty, *AnonConst.
type Term interface{ term() }

func (*Ty) term()        {}
func (*AnonConst) term() {}

// BoundPolarityKind is the tag of a BoundPolarity.
type BoundPolarityKind uint8

const (
	BoundPositive BoundPolarityKind = iota
	BoundNegative                   // `!Trait`
	BoundMaybe                      // `?Trait`
)

// BoundPolarity is the polarity of a trait bound; Span is the `!`/`?`.
type BoundPolarity struct {
	Kind BoundPolarityKind
	Span base.Span
}

// BoundConstnessKind is the tag of a BoundConstness.
type BoundConstnessKind uint8

const (
	BoundConstNever  BoundConstnessKind = iota
	BoundConstAlways                    // `const Trait`
	BoundConstMaybe                     // `[const] Trait` / `~const Trait`
)

// BoundConstness is the constness modifier of a trait bound.
type BoundConstness struct {
	Kind BoundConstnessKind
	Span base.Span
}

// BoundAsyncness is the `async` modifier of a trait bound.
type BoundAsyncness struct {
	Async bool
	Span  base.Span
}

// TraitBoundModifiers are the modifiers of a trait bound.
type TraitBoundModifiers struct {
	Constness BoundConstness
	Asyncness BoundAsyncness
	Polarity  BoundPolarity
}

// GenericBound is a bound on a type or lifetime.
// Implementations: *PolyTraitRef, *Lifetime (outlives), *PreciseCapturing.
type GenericBound interface {
	BoundSpan() base.Span
	genericBound()
}

// PreciseCapturing is `use<'a, T>` in an `impl Trait` bound list.
type PreciseCapturing struct {
	Args []PreciseCapturingArg
	Span base.Span
}

func (p *PolyTraitRef) BoundSpan() base.Span     { return p.Span }
func (l *Lifetime) BoundSpan() base.Span         { return l.Ident.Span }
func (p *PreciseCapturing) BoundSpan() base.Span { return p.Span }
func (*PolyTraitRef) genericBound()              {}
func (*Lifetime) genericBound()                  {}
func (*PreciseCapturing) genericBound()          {}

// PreciseCapturingArg is an argument of `use<..>`.
// Implementations: *Lifetime, *PreciseCapturingPath.
type PreciseCapturingArg interface{ preciseCapturingArg() }

// PreciseCapturingPath is a type or const parameter in `use<..>`.
type PreciseCapturingPath struct {
	Path Path
	ID   NodeId
}

func (*Lifetime) preciseCapturingArg()             {}
func (*PreciseCapturingPath) preciseCapturingArg() {}

// GenericParamKind is the kind of a generic parameter.
// Implementations: *GenericParamLifetime, *GenericParamType,
// *GenericParamConst.
type GenericParamKind interface{ genericParamKind() }

// GenericParamLifetime is a lifetime parameter (`'a: 'b`).
type GenericParamLifetime struct{}

// GenericParamType is a type parameter with an optional default.
type GenericParamType struct {
	Default *Ty
}

// GenericParamConst is `const N: T = D`; Span covers the whole parameter.
type GenericParamConst struct {
	Ty      *Ty
	Span    base.Span
	Default *AnonConst
}

func (*GenericParamLifetime) genericParamKind() {}
func (*GenericParamType) genericParamKind()     {}
func (*GenericParamConst) genericParamKind()    {}

// GenericParam is a lifetime, type or const parameter.
type GenericParam struct {
	ID            NodeId
	Ident         base.Ident
	Attrs         []*Attribute
	Bounds        []GenericBound
	IsPlaceholder bool
	Kind          GenericParamKind
	ColonSpan     OptSpan
	Tokens        TokenStream
}

// Span returns the parameter's span as rustc computes it.
func (p *GenericParam) Span() base.Span {
	switch k := p.Kind.(type) {
	case *GenericParamType:
		if k.Default != nil {
			return p.Ident.Span.To(k.Default.Span)
		}
	case *GenericParamConst:
		return k.Span
	}
	return p.Ident.Span
}

// Generics are the generic parameters and where clause of a declaration.
type Generics struct {
	Params      []*GenericParam
	WhereClause WhereClause
	Span        base.Span
}

// WhereClause is a `where` clause.
type WhereClause struct {
	HasWhereToken bool
	Predicates    []*WherePredicate
	Span          base.Span
}

// IsEmpty reports whether no where clause was written.
func (w *WhereClause) IsEmpty() bool { return !w.HasWhereToken && len(w.Predicates) == 0 }

// WherePredicate is one predicate of a where clause.
type WherePredicate struct {
	Attrs         []*Attribute
	Kind          WherePredicateKind
	ID            NodeId
	Span          base.Span
	IsPlaceholder bool
	Tokens        TokenStream
}

// WherePredicateKind is a where predicate.
// Implementations: *WhereBoundPredicate, *WhereRegionPredicate.
type WherePredicateKind interface{ wherePredicateKind() }

// WhereBoundPredicate is `for<'c> Foo: Send + Clone + 'c`.
type WhereBoundPredicate struct {
	BoundGenericParams []*GenericParam
	BoundedTy          *Ty
	Bounds             []GenericBound
}

// WhereRegionPredicate is `'a: 'b + 'c`.
type WhereRegionPredicate struct {
	Lifetime Lifetime
	Bounds   []GenericBound
}

func (*WhereBoundPredicate) wherePredicateKind()  {}
func (*WhereRegionPredicate) wherePredicateKind() {}

// Crate is the root of a parsed crate.
type Crate struct {
	ID            NodeId
	Attrs         []*Attribute
	Items         []*Item
	Spans         ModSpans
	IsPlaceholder bool
}

// AnonConst is an expression evaluated as a constant: array lengths, const
// generic arguments, enum discriminants, inline consts.
type AnonConst struct {
	ID    NodeId
	Value *Expr
}

// QSelf is the `<Ty as Trait>` part of a qualified path; Position is the
// number of path segments that belong to the trait.
type QSelf struct {
	Ty       *Ty
	PathSpan base.Span
	Position int
}

// TraitRef is a reference to a trait in a bound or impl header.
type TraitRef struct {
	Path  Path
	RefID NodeId
}

// PolyTraitRef is a possibly higher-ranked trait bound such as
// `for<'a> [const] Trait<'a>`.
type PolyTraitRef struct {
	BoundGenericParams []*GenericParam
	Modifiers          TraitBoundModifiers
	TraitRef           TraitRef
	Span               base.Span
	// Parens is true for `(Trait)`.
	Parens bool
}

// Pat is a pattern.
type Pat struct {
	ID   NodeId
	Kind PatKind
	Span base.Span
}

// PatKind is the kind of a pattern. Implementations: *PatMissing, *PatWild,
// *PatIdent, *PatStruct, *PatTupleStruct, *PatOr, *PatPath, *PatTuple,
// *PatDeref, *PatRef, *PatExpr, *PatRange, *PatSlice, *PatRest, *PatNever,
// *PatGuard, *PatParen, *MacCall.
type PatKind interface{ patKind() }

// PatMissing is a missing pattern, e.g. for a parameter in `fn f(u32)`.
type PatMissing struct{}

// PatWild is `_`.
type PatWild struct{}

// PatIdent is a binding `ref mut x @ sub`, or a bare path that resolves to
// a unit struct/variant/const.
type PatIdent struct {
	Binding BindingMode
	Ident   base.Ident
	Sub     *Pat
}

// PatStruct is `Path { a, b: p, .. }`.
type PatStruct struct {
	QSelf  *QSelf
	Path   Path
	Fields []*PatField
	Rest   PatFieldsRest
}

// PatTupleStruct is `Path(a, b)`.
type PatTupleStruct struct {
	QSelf *QSelf
	Path  Path
	Pats  []*Pat
}

// PatOr is `a | b`.
type PatOr struct {
	Pats []*Pat
}

// PatPath is a path pattern such as `A::B` or `<T as Trait>::C`.
type PatPath struct {
	QSelf *QSelf
	Path  Path
}

// PatTuple is `(a, b)`.
type PatTuple struct {
	Pats []*Pat
}

// PatDeref is `deref!(p)`.
type PatDeref struct {
	Pat *Pat
}

// PatRef is `&p`, `&mut p` or `&pin const p`.
type PatRef struct {
	Pat    *Pat
	Pinned Pinnedness
	Mut    Mutability
}

// PatExpr is a literal or path expression used as a pattern.
type PatExpr struct {
	Expr *Expr
}

// RangeEnd is the end kind of a range pattern.
type RangeEnd uint8

const (
	RangeEndExcluded          RangeEnd = iota // `..`
	RangeEndIncludedDotDotDot                 // `...`
	RangeEndIncludedDotDotEq                  // `..=`
)

// IsIncluded reports whether the end is inclusive.
func (e RangeEnd) IsIncluded() bool { return e != RangeEndExcluded }

// PatRange is `a..=b`, `a..`, `..=b`; End/Start may be nil.
type PatRange struct {
	Start, End *Expr
	EndKind    RangeEnd
	EndSpan    base.Span // span of the range operator
}

// PatSlice is `[a, b, ..]`.
type PatSlice struct {
	Pats []*Pat
}

// PatRest is `..` in tuple, slice and tuple struct patterns.
type PatRest struct{}

// PatNever is the never pattern `!`.
type PatNever struct{}

// PatGuard is `p if cond` (guard patterns).
type PatGuard struct {
	Pat   *Pat
	Guard *Guard
}

// PatParen is `(p)`.
type PatParen struct {
	Pat *Pat
}

func (*PatMissing) patKind()     {}
func (*PatWild) patKind()        {}
func (*PatIdent) patKind()       {}
func (*PatStruct) patKind()      {}
func (*PatTupleStruct) patKind() {}
func (*PatOr) patKind()          {}
func (*PatPath) patKind()        {}
func (*PatTuple) patKind()       {}
func (*PatDeref) patKind()       {}
func (*PatRef) patKind()         {}
func (*PatExpr) patKind()        {}
func (*PatRange) patKind()       {}
func (*PatSlice) patKind()       {}
func (*PatRest) patKind()        {}
func (*PatNever) patKind()       {}
func (*PatGuard) patKind()       {}
func (*PatParen) patKind()       {}
func (*MacCall) patKind()        {}

// PatFieldsRest says whether a struct pattern ends in `..`.
type PatFieldsRest struct {
	Rest bool
	Span base.Span // of the `..`
}

// PatField is `a: p` or shorthand `a` in a struct pattern.
type PatField struct {
	Ident         base.Ident
	Pat           *Pat
	IsShorthand   bool
	Attrs         []*Attribute
	ID            NodeId
	Span          base.Span
	IsPlaceholder bool
	Tokens        TokenStream
}

// ByRef says whether a binding is by reference.
type ByRef struct {
	Yes    bool
	Pinned Pinnedness
	Mut    Mutability
}

// BindingMode is the binding mode of an identifier pattern: `ref`,
// `ref mut`, `mut`, `mut ref pin const`, ...
type BindingMode struct {
	ByRef ByRef
	Mut   Mutability
}

// PrefixStr renders the binding mode keywords.
func (b BindingMode) PrefixStr() string {
	s := ""
	if b.Mut == MutMut {
		s = "mut "
	}
	if b.ByRef.Yes {
		s += "ref "
		if b.ByRef.Pinned == Pinned {
			s += "pin "
			if b.ByRef.Mut == MutNot {
				s += "const "
			}
		}
		if b.ByRef.Mut == MutMut {
			s += "mut "
		}
	}
	return s
}

// Walk calls f on p and, while f returns true, on its sub-patterns in
// pre-order (rustc's `Pat::walk`).
func (p *Pat) Walk(f func(*Pat) bool) {
	if !f(p) {
		return
	}
	switch k := p.Kind.(type) {
	case *PatIdent:
		if k.Sub != nil {
			k.Sub.Walk(f)
		}
	case *PatStruct:
		for _, fp := range k.Fields {
			fp.Pat.Walk(f)
		}
	case *PatTupleStruct:
		walkPats(k.Pats, f)
	case *PatTuple:
		walkPats(k.Pats, f)
	case *PatSlice:
		walkPats(k.Pats, f)
	case *PatOr:
		walkPats(k.Pats, f)
	case *PatDeref:
		k.Pat.Walk(f)
	case *PatRef:
		k.Pat.Walk(f)
	case *PatParen:
		k.Pat.Walk(f)
	case *PatGuard:
		k.Pat.Walk(f)
	}
}

func walkPats(ps []*Pat, f func(*Pat) bool) {
	for _, p := range ps {
		p.Walk(f)
	}
}

// IsRest reports whether p is `..`.
func (p *Pat) IsRest() bool { _, ok := p.Kind.(*PatRest); return ok }

// Ty is a type.
type Ty struct {
	ID   NodeId
	Kind TyKind
	Span base.Span
}

// TyKind is the kind of a type. Implementations: *TySlice, *TyArray,
// *TyPtr, *TyRef, *TyPinnedRef, *FnPtrTy, *UnsafeBinderTy, *TyNever,
// *TyTup, *TyPath, *TyTraitObject, *TyImplTrait, *TyParen, *TyInfer,
// *TyImplicitSelf, *MacCall, *TyCVarArgs, *TyPat, *TyFieldOf, *TyView,
// *TyGcaMacro.
type TyKind interface{ tyKind() }

// TySlice is `[T]`.
type TySlice struct {
	Elem *Ty
}

// TyArray is `[T; N]`.
type TyArray struct {
	Elem *Ty
	Len  *AnonConst
}

// TyPtr is `*const T` or `*mut T`.
type TyPtr struct {
	Elem *Ty
	Mut  Mutability
}

// TyRef is `&'a mut T`; Lifetime is nil when elided.
type TyRef struct {
	Lifetime *Lifetime
	Elem     *Ty
	Mut      Mutability
}

// TyPinnedRef is `&'a pin mut T`.
type TyPinnedRef struct {
	Lifetime *Lifetime
	Elem     *Ty
	Mut      Mutability
}

// FnPtrTy is a function pointer type `for<'a> unsafe extern "C" fn(A) -> B`.
type FnPtrTy struct {
	Safety        Safety
	Ext           Extern
	GenericParams []*GenericParam
	Decl          *FnDecl
	DeclSpan      base.Span
}

// UnsafeBinderTy is `unsafe<'a> &'a T`.
type UnsafeBinderTy struct {
	GenericParams []*GenericParam
	InnerTy       *Ty
}

// TyNever is `!`.
type TyNever struct{}

// TyTup is `(A, B)`; `()` has no elements.
type TyTup struct {
	Elems []*Ty
}

// TyPath is a path type, optionally qualified.
type TyPath struct {
	QSelf *QSelf
	Path  Path
}

// TraitObjectSyntax says whether a trait object was written with `dyn`.
type TraitObjectSyntax uint8

const (
	TraitObjectDyn TraitObjectSyntax = iota
	TraitObjectNone
)

// TyTraitObject is `dyn A + B` or bare `A + B`.
type TyTraitObject struct {
	Bounds []GenericBound
	Syntax TraitObjectSyntax
}

// TyImplTrait is `impl A + B + use<'a>`; ID is the opaque type's id.
type TyImplTrait struct {
	ID     NodeId
	Bounds []GenericBound
}

// TyParen is `(T)`.
type TyParen struct {
	Ty *Ty
}

// TyInfer is `_`.
type TyInfer struct{}

// TyImplicitSelf is the implicit type of `self` / `&self` parameters.
type TyImplicitSelf struct{}

// TyCVarArgs is the `...` of a C-variadic function.
type TyCVarArgs struct{}

// TyPat is a pattern type `T is pat`.
type TyPat struct {
	Ty  *Ty
	Pat *TyPattern
}

// TyFieldOf is `field_of!(Container, field)` / `field_of!(Enum, Variant.field)`.
type TyFieldOf struct {
	Ty      *Ty
	Variant base.Ident // Name "" when absent
	Field   base.Ident
}

// TyView is a view type `T.{a, b}`.
type TyView struct {
	Ty     *Ty
	Fields []base.Ident
}

// TyGcaMacro is a `type_const!`-style generic const argument macro type.
type TyGcaMacro struct {
	Expr *Expr
}

func (*TySlice) tyKind()        {}
func (*TyArray) tyKind()        {}
func (*TyPtr) tyKind()          {}
func (*TyRef) tyKind()          {}
func (*TyPinnedRef) tyKind()    {}
func (*FnPtrTy) tyKind()        {}
func (*UnsafeBinderTy) tyKind() {}
func (*TyNever) tyKind()        {}
func (*TyTup) tyKind()          {}
func (*TyPath) tyKind()         {}
func (*TyTraitObject) tyKind()  {}
func (*TyImplTrait) tyKind()    {}
func (*TyParen) tyKind()        {}
func (*TyInfer) tyKind()        {}
func (*TyImplicitSelf) tyKind() {}
func (*MacCall) tyKind()        {}
func (*TyCVarArgs) tyKind()     {}
func (*TyPat) tyKind()          {}
func (*TyFieldOf) tyKind()      {}
func (*TyView) tyKind()         {}
func (*TyGcaMacro) tyKind()     {}

// IsImplicitSelf reports whether t is the implicit `self` type.
func (t *Ty) IsImplicitSelf() bool { _, ok := t.Kind.(*TyImplicitSelf); return ok }

// IsUnit reports whether t is `()`.
func (t *Ty) IsUnit() bool { k, ok := t.Kind.(*TyTup); return ok && len(k.Elems) == 0 }

// PeelRefs strips reference types.
func (t *Ty) PeelRefs() *Ty {
	for {
		switch k := t.Kind.(type) {
		case *TyRef:
			t = k.Elem
		case *TyPinnedRef:
			t = k.Elem
		default:
			return t
		}
	}
}

// IsMaybeParenthesisedInfer reports whether t is `_` possibly in parens.
func (t *Ty) IsMaybeParenthesisedInfer() bool {
	for {
		switch k := t.Kind.(type) {
		case *TyInfer:
			return true
		case *TyParen:
			t = k.Ty
		default:
			return false
		}
	}
}

// TyPattern is the pattern of a pattern type (rustc's TyPat).
type TyPattern struct {
	ID   NodeId
	Kind TyPatKind
	Span base.Span
}

// TyPatKind is a pattern-type pattern. Implementations: *TyPatRange,
// *TyPatNotNull, *TyPatOr.
type TyPatKind interface{ tyPatKind() }

// TyPatRange is `a..=b` with optional ends.
type TyPatRange struct {
	Start, End *AnonConst
	EndKind    RangeEnd
	EndSpan    base.Span
}

// TyPatNotNull is `!null`.
type TyPatNotNull struct{}

// TyPatOr is `p | q`.
type TyPatOr struct {
	Pats []*TyPattern
}

func (*TyPatRange) tyPatKind()   {}
func (*TyPatNotNull) tyPatKind() {}
func (*TyPatOr) tyPatKind()      {}

// SafetyKind is the tag of a Safety.
type SafetyKind uint8

const (
	SafetyDefault SafetyKind = iota
	SafetyUnsafe             // `unsafe`
	SafetySafe               // `safe`
)

// Safety is an explicit or default safety qualifier.
type Safety struct {
	Kind SafetyKind
	Span base.Span
}

// Const is an optional `const` qualifier.
type Const struct {
	Yes  bool
	Span base.Span
}

// DefaultnessKind is the tag of a Defaultness.
type DefaultnessKind uint8

const (
	DefaultnessImplicit DefaultnessKind = iota
	DefaultnessDefault                  // `default`
	DefaultnessFinal                    // `final`
)

// Defaultness is an item's `default`/`final` qualifier.
type Defaultness struct {
	Kind DefaultnessKind
	Span base.Span
}

// ImplPolarity is `impl Trait` or `impl !Trait`.
type ImplPolarity struct {
	Negative bool
	Span     base.Span // of the `!`
}

// CoroutineKind is the kind of coroutine an `async`/`gen` marker creates.
type CoroutineKind uint8

const (
	CoroutineAsync CoroutineKind = iota
	CoroutineGen
	CoroutineAsyncGen
)

// String returns the keywords, e.g. "async gen".
func (k CoroutineKind) String() string {
	switch k {
	case CoroutineAsync:
		return "async"
	case CoroutineGen:
		return "gen"
	}
	return "async gen"
}

// CoroutineMarker is an `async`, `gen` or `async gen` marker on a function
// or closure, with the ids of the desugared closure and opaque type.
type CoroutineMarker struct {
	Kind              CoroutineKind
	Span              base.Span
	ClosureID         NodeId
	ReturnImplTraitID NodeId
}

// FnRetTy is a function's return type; Ty is nil for the default `()`,
// in which case Span is where the type would be.
type FnRetTy struct {
	Ty   *Ty
	Span base.Span
}

// RetSpan returns the span of the written type or of the default position.
func (r *FnRetTy) RetSpan() base.Span {
	if r.Ty != nil {
		return r.Ty.Span
	}
	return r.Span
}

// FnDecl is a function's parameters and return type.
type FnDecl struct {
	Inputs []*Param
	Output FnRetTy
}

// HasSelf reports whether the first parameter is `self`.
func (d *FnDecl) HasSelf() bool { return len(d.Inputs) > 0 && d.Inputs[0].IsSelf() }

// CVariadic reports whether the last parameter is `...`.
func (d *FnDecl) CVariadic() bool {
	if n := len(d.Inputs); n > 0 {
		_, ok := d.Inputs[n-1].Ty.Kind.(*TyCVarArgs)
		return ok
	}
	return false
}

// Param is a function or closure parameter.
type Param struct {
	Attrs           []*Attribute
	Ty              *Ty
	Pat             *Pat
	ID              NodeId
	Span            base.Span
	IsPlaceholder   bool
	HasConstKeyword bool
	Tokens          TokenStream
}

// IsSelf reports whether p is a `self` parameter.
func (p *Param) IsSelf() bool {
	k, ok := p.Pat.Kind.(*PatIdent)
	return ok && k.Ident.Name == KwSelfLower
}

// SelfKindTag is the tag of a SelfKind.
type SelfKindTag uint8

const (
	SelfValue    SelfKindTag = iota // `self`, `mut self`
	SelfRegion                      // `&'a self`, `&'a mut self`
	SelfPinned                      // `&'a pin const self`
	SelfExplicit                    // `self: T`
)

// ExplicitSelf describes a `self` parameter.
type ExplicitSelf struct {
	Kind     SelfKindTag
	Lifetime *Lifetime // for SelfRegion/SelfPinned
	Ty       *Ty       // for SelfExplicit
	Mut      Mutability
	Span     base.Span
}

// ToSelf describes p if it is a `self` parameter.
func (p *Param) ToSelf() (ExplicitSelf, bool) {
	k, ok := p.Pat.Kind.(*PatIdent)
	if !ok || k.Binding.ByRef.Yes || k.Ident.Name != KwSelfLower {
		return ExplicitSelf{}, false
	}
	switch t := p.Ty.Kind.(type) {
	case *TyImplicitSelf:
		return ExplicitSelf{Kind: SelfValue, Mut: k.Binding.Mut, Span: p.Pat.Span}, true
	case *TyRef:
		if t.Elem.IsImplicitSelf() {
			return ExplicitSelf{Kind: SelfRegion, Lifetime: t.Lifetime, Mut: t.Mut, Span: p.Pat.Span}, true
		}
	case *TyPinnedRef:
		if t.Elem.IsImplicitSelf() {
			return ExplicitSelf{Kind: SelfPinned, Lifetime: t.Lifetime, Mut: t.Mut, Span: p.Pat.Span}, true
		}
	}
	return ExplicitSelf{Kind: SelfExplicit, Ty: p.Ty, Mut: k.Binding.Mut, Span: p.Pat.Span.To(p.Ty.Span)}, true
}

// ConstParamIdent returns the identifier of an argument-position const
// parameter (`const N: usize` in a fn signature).
func (p *Param) ConstParamIdent() (base.Ident, bool) {
	if !p.HasConstKeyword {
		return base.Ident{}, false
	}
	if k, ok := p.Pat.Kind.(*PatIdent); ok && k.Binding == (BindingMode{}) && k.Sub == nil {
		return k.Ident, true
	}
	return base.Ident{}, false
}

// ExternKind is the tag of an Extern.
type ExternKind uint8

const (
	ExternNone     ExternKind = iota
	ExternImplicit            // `extern fn`
	ExternExplicit            // `extern "C" fn`
)

// Extern is the ABI qualifier of a function or function pointer; Span is
// the `extern` keyword.
type Extern struct {
	Kind ExternKind
	Abi  StrLit // for ExternExplicit
	Span base.Span
}

// FnHeader holds a function's qualifiers.
type FnHeader struct {
	Constness       Const
	CoroutineMarker *CoroutineMarker
	Safety          Safety
	Ext             Extern
}

// HasQualifiers reports whether any qualifier was written.
func (h *FnHeader) HasQualifiers() bool {
	return h.Safety.Kind == SafetyUnsafe || h.CoroutineMarker != nil || h.Constness.Yes ||
		h.Ext.Kind != ExternNone
}

// FnSig is a function signature.
type FnSig struct {
	Header FnHeader
	Decl   *FnDecl
	Span   base.Span
}

// VisibilityKind is the tag of a Visibility.
type VisibilityKind uint8

const (
	VisInherited  VisibilityKind = iota
	VisPublic                    // `pub`
	VisRestricted                // `pub(crate)`, `pub(in path)`, ...
)

// Visibility is an item's visibility. For VisRestricted, Path, ID and
// Shorthand (`pub(crate)` rather than `pub(in crate)`) are set.
type Visibility struct {
	Kind      VisibilityKind
	Path      *Path
	ID        NodeId
	Shorthand bool
	Span      base.Span
}

// RestrictionKind is the restriction of `impl`/`mut` restrictions.
type RestrictionKind struct {
	Restricted bool
	Path       *Path
	ID         NodeId
	Shorthand  bool
}

// ImplRestriction is `impl(crate)` on a trait.
type ImplRestriction struct {
	Kind RestrictionKind
	Span base.Span
}

// MutRestriction is `mut(crate)` on a field.
type MutRestriction struct {
	Kind RestrictionKind
	Span base.Span
}

// StrStyle is cooked or raw (with `#` count).
type StrStyle struct {
	Raw bool
	N   uint8
}

// StrLit is a string literal in an ABI or similar position.
type StrLit struct {
	Symbol          string
	Suffix          string
	SymbolUnescaped string
	Style           StrStyle
	Span            base.Span
}

// AsTokenLit converts s back to a token literal.
func (s *StrLit) AsTokenLit() Lit {
	if s.Style.Raw {
		return Lit{Kind: LitStrRaw, N: s.Style.N, Symbol: s.Symbol, Suffix: s.Suffix}
	}
	return Lit{Kind: LitStr, Symbol: s.Symbol, Suffix: s.Suffix}
}
