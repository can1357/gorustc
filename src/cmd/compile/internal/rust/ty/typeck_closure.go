package ty

import (
	"fmt"
	"strconv"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
)

// Closure capture data recorded by type checking: ports of
// rustc_middle/src/hir/place.rs and the capture part of
// rustc_middle/src/ty/closure.rs.

// HirPlaceBaseKind is the variant of a [HirPlaceBase].
type HirPlaceBaseKind uint8

const (
	// PlaceRvalue is a temporary.
	PlaceRvalue HirPlaceBaseKind = iota
	// PlaceStaticItem is a named static.
	PlaceStaticItem
	// PlaceLocal is a local variable (Local).
	PlaceLocal
	// PlaceUpvar is an upvar referenced through the closure environment
	// (Upvar).
	PlaceUpvar
)

// HirPlaceBase is the outermost value a [HirPlace] starts from (rustc
// hir::place::PlaceBase). It is comparable.
type HirPlaceBase struct {
	Kind  HirPlaceBaseKind
	Local hir.HirId
	Upvar UpvarId
}

func (b HirPlaceBase) String() string {
	switch b.Kind {
	case PlaceRvalue:
		return "Rvalue"
	case PlaceStaticItem:
		return "StaticItem"
	case PlaceLocal:
		return "Local(" + b.Local.String() + ")"
	}
	return "Upvar(" + b.Upvar.String() + ")"
}

// HirProjectionKindTag is the variant of a [HirProjectionKind].
type HirProjectionKindTag uint8

const (
	// ProjDeref dereferences a pointer, reference or Box.
	ProjDeref HirProjectionKindTag = iota
	// ProjField is `B.F`, identified by field and variant index.
	ProjField
	// ProjIndex is `B[x]` (the index is not kept).
	ProjIndex
	// ProjSubslice is `B[x..y]`.
	ProjSubslice
	// ProjOpaqueCast converts an opaque type to its hidden type.
	ProjOpaqueCast
	// ProjUnwrapUnsafeBinder is `unwrap_binder!(B)`.
	ProjUnwrapUnsafeBinder
)

var projKindNames = [...]string{"Deref", "Field", "Index", "Subslice", "OpaqueCast", "UnwrapUnsafeBinder"}

// HirProjectionKind is rustc's hir::place::ProjectionKind (comparable).
type HirProjectionKind struct {
	Tag     HirProjectionKindTag
	Field   int // ProjField
	Variant int // ProjField
}

func (k HirProjectionKind) String() string {
	if k.Tag == ProjField {
		return fmt.Sprintf("Field(%d, %d)", k.Field, k.Variant)
	}
	return projKindNames[k.Tag]
}

// FieldProjection returns ProjectionKind::Field(field, variant).
func FieldProjection(field, variant int) HirProjectionKind {
	return HirProjectionKind{Tag: ProjField, Field: field, Variant: variant}
}

// HirProjection is one projection step and the type it produces.
type HirProjection struct {
	Ty   *Ty
	Kind HirProjectionKind
}

// HirPlace is how a value is located in memory, as computed on HIR (rustc
// hir::place::Place).
type HirPlace struct {
	BaseTy      *Ty
	Base        HirPlaceBase
	Projections []HirProjection
}

// Ty returns the type after all projections.
func (p *HirPlace) Ty() *Ty {
	if n := len(p.Projections); n > 0 {
		return p.Projections[n-1].Ty
	}
	return p.BaseTy
}

// TyBeforeProjection returns the type immediately before projection i.
func (p *HirPlace) TyBeforeProjection(i int) *Ty {
	if i >= len(p.Projections) {
		base.Bugf("ty: projection index %d out of range", i)
	}
	if i == 0 {
		return p.BaseTy
	}
	return p.Projections[i-1].Ty
}

// DerefTys returns the types that are dereferenced to access the place,
// innermost-applied last (rustc deref_tys order: reverse application).
func (p *HirPlace) DerefTys() []*Ty {
	var out []*Ty
	for i := len(p.Projections) - 1; i >= 0; i-- {
		if p.Projections[i].Kind.Tag == ProjDeref {
			out = append(out, p.TyBeforeProjection(i))
		}
	}
	return out
}

// Equal reports whether p and q are the same place.
func (p *HirPlace) Equal(q *HirPlace) bool {
	if p.BaseTy != q.BaseTy || p.Base != q.Base || len(p.Projections) != len(q.Projections) {
		return false
	}
	for i := range p.Projections {
		if p.Projections[i] != q.Projections[i] {
			return false
		}
	}
	return true
}

// PlaceWithHirId is a place together with the expression or pattern
// producing it.
type PlaceWithHirId struct {
	HirId hir.HirId
	Place HirPlace
}

// UpvarPath names the root variable of an upvar.
type UpvarPath struct {
	HirId hir.HirId
}

// UpvarId identifies an upvar: the root variable and the closure capturing
// it (rustc UpvarId).
type UpvarId struct {
	VarPath       UpvarPath
	ClosureExprId base.DefId
}

// NewUpvarId returns the upvar of variable varHirId in closure.
func NewUpvarId(varHirId hir.HirId, closure base.DefId) UpvarId {
	return UpvarId{VarPath: UpvarPath{varHirId}, ClosureExprId: closure}
}

func (u UpvarId) String() string {
	return fmt.Sprintf("UpvarId(%v;%d:%d)", u.VarPath.HirId, u.ClosureExprId.Krate, u.ClosureExprId.Index)
}

// BorrowKind is the kind of borrow of an upvar captured by reference
// (rustc ty::BorrowKind). The order of the constants is load-bearing:
// a larger kind is a stronger borrow.
type BorrowKind uint8

const (
	// BorrowImmutable: immutable and aliasable.
	BorrowImmutable BorrowKind = iota
	// BorrowUniqueImmutable: immutable but not aliasable (needed to mutate
	// through a captured `&mut`).
	BorrowUniqueImmutable
	// BorrowMutable: mutable and not aliasable.
	BorrowMutable
)

func (k BorrowKind) String() string {
	return [...]string{"Immutable", "UniqueImmutable", "Mutable"}[k]
}

// BorrowKindFromMutbl returns the borrow kind for an `&m` borrow.
func BorrowKindFromMutbl(m Mutability) BorrowKind {
	if m == Mut {
		return BorrowMutable
	}
	return BorrowImmutable
}

// ToMutblLossy returns a mutability whose `&m` permits the borrow
// (UniqueImmutable needs `&mut`).
func (k BorrowKind) ToMutblLossy() Mutability {
	if k == BorrowImmutable {
		return Immut
	}
	return Mut
}

// UpvarCaptureKind is the variant of an [UpvarCapture].
type UpvarCaptureKind uint8

const (
	// CaptureByValue: moved into the closure.
	CaptureByValue UpvarCaptureKind = iota
	// CaptureByUse: captured by `use` (ergonomic clones).
	CaptureByUse
	// CaptureByRef: captured by reference of kind Borrow.
	CaptureByRef
)

// UpvarCapture is how an upvar is captured (rustc UpvarCapture).
type UpvarCapture struct {
	Kind   UpvarCaptureKind
	Borrow BorrowKind // CaptureByRef
}

// ByRefCapture returns UpvarCapture::ByRef(k).
func ByRefCapture(k BorrowKind) UpvarCapture { return UpvarCapture{Kind: CaptureByRef, Borrow: k} }

func (c UpvarCapture) String() string {
	switch c.Kind {
	case CaptureByValue:
		return "ByValue"
	case CaptureByUse:
		return "ByUse"
	}
	return "ByRef(" + c.Borrow.String() + ")"
}

// PartialCmp compares two captures by strength: by-value and by-use are
// stronger than any by-ref, by-refs compare by borrow kind, and by-value
// and by-use are incomparable (ok false), as rustc's PartialOrd.
func (c UpvarCapture) PartialCmp(o UpvarCapture) (cmp int, ok bool) {
	cRef, oRef := c.Kind == CaptureByRef, o.Kind == CaptureByRef
	switch {
	case cRef && oRef:
		return int(c.Borrow) - int(o.Borrow), true
	case cRef:
		return -1, true
	case oRef:
		return 1, true
	case c.Kind == o.Kind:
		return 0, true
	}
	return 0, false
}

// CaptureInfo is the capture kind of a place and the expressions that led
// to it (rustc CaptureInfo); absent ids are hir.InvalidHirId.
type CaptureInfo struct {
	CaptureKindExprId hir.HirId
	PathExprId        hir.HirId
	CaptureKind       UpvarCapture
}

// CapturedPlace is a place captured by a closure (rustc CapturedPlace).
type CapturedPlace struct {
	// VarIdent is the root variable's name and span.
	VarIdent base.Ident
	Place    HirPlace
	Info     CaptureInfo
	// Mutability says whether the captured place can be mutated.
	Mutability Mutability
}

// ToSymbol returns the debug name of the capture, `name__field1__field2`
// (derefs and opaque casts are skipped, unsafe-binder unwraps add
// `__unwrap`).
func (c *CapturedPlace) ToSymbol() string {
	s := c.VarIdent.Name
	t := c.Place.BaseTy
	for _, proj := range c.Place.Projections {
		switch proj.Kind.Tag {
		case ProjField:
			switch t.Kind() {
			case Tuple:
				s += "__" + strconv.Itoa(proj.Kind.Field)
			case Adt:
				s += "__" + t.AdtDef().Variant(proj.Kind.Variant).Fields[proj.Kind.Field].Name
			default:
				base.Bugf("ty: unexpected type %v for Field projection", t)
			}
		case ProjUnwrapUnsafeBinder:
			s += "__unwrap"
		case ProjDeref, ProjOpaqueCast:
		default:
			base.Bugf("ty: unexpected projection %v in captured place", proj.Kind)
		}
		t = proj.Ty
	}
	return s
}

// ToString renders the captured place as rustc's
// place_to_string_for_capture (`*a.b`, `t.0`, `unwrap_binder!(x)`).
func (c *CapturedPlace) ToString() string {
	return PlaceToStringForCapture(c.VarIdent.Name, &c.Place)
}

// PlaceToStringForCapture renders an upvar place whose root variable is
// named varName.
func PlaceToStringForCapture(varName string, p *HirPlace) string {
	if p.Base.Kind != PlaceUpvar {
		base.Bugf("ty: capture information should only contain upvars")
	}
	s := varName
	for i, proj := range p.Projections {
		switch proj.Kind.Tag {
		case ProjDeref:
			s = "*" + s
		case ProjField:
			t := p.TyBeforeProjection(i)
			switch t.Kind() {
			case Adt:
				s += "." + t.AdtDef().Variant(proj.Kind.Variant).Fields[proj.Kind.Field].Name
			case Tuple:
				s += "." + strconv.Itoa(proj.Kind.Field)
			default:
				base.Bugf("ty: field projection applied to %v", t)
			}
		case ProjUnwrapUnsafeBinder:
			s = "unwrap_binder!(" + s + ")"
		case ProjOpaqueCast:
		default:
			base.Bugf("ty: %v unexpected because it isn't captured", proj.Kind)
		}
	}
	return s
}

// GetRootVariable returns the root variable of the captured place.
func (c *CapturedPlace) GetRootVariable() hir.HirId {
	if c.Place.Base.Kind != PlaceUpvar {
		base.Bugf("ty: expected upvar, found %v", c.Place.Base)
	}
	return c.Place.Base.Upvar.VarPath.HirId
}

// GetClosureLocalDefId returns the closure that captured the place.
func (c *CapturedPlace) GetClosureLocalDefId() base.DefId {
	if c.Place.Base.Kind != PlaceUpvar {
		base.Bugf("ty: expected upvar, found %v", c.Place.Base)
	}
	return c.Place.Base.Upvar.ClosureExprId
}

// IsByRef reports whether the place is captured by reference.
func (c *CapturedPlace) IsByRef() bool { return c.Info.CaptureKind.Kind == CaptureByRef }

// IsAncestorOrSameCapture reports whether the projection list ancestor is a
// prefix of (or equal to) capture, assuming the same root variable.
func IsAncestorOrSameCapture(ancestor, capture []HirProjectionKind) bool {
	if len(ancestor) > len(capture) {
		return false
	}
	for i := range ancestor {
		if ancestor[i] != capture[i] {
			return false
		}
	}
	return true
}

// AnalyzeCoroutineClosureCaptures matches each capture of a
// coroutine-closure (parent) with the captures of its coroutine (child)
// that refine it, calling f with both field indices and captures for
// every match in order (rustc analyze_coroutine_closure_captures, with the
// generator turned into a callback). Every parent capture must be used at
// least once and every child capture matched.
func AnalyzeCoroutineClosureCaptures(parent, child []*CapturedPlace, f func(parentIdx int, parent *CapturedPlace, childIdx int, child *CapturedPlace)) {
	ci := 0
	for pi, p := range parent {
		used := false
		for ci < len(child) && childPrefixMatchesParentProjections(p, child[ci]) {
			c := child[ci]
			if len(c.Place.Projections) < len(p.Place.Projections) {
				base.Bugf("ty: parent capture %s expected to be a prefix of child capture %s", p.ToString(), c.ToString())
			}
			f(pi, p, ci, c)
			ci++
			used = true
		}
		if !used {
			base.Bugf("ty: captured %s but it was not used in the child coroutine", p.ToString())
		}
	}
	if ci != len(child) {
		base.Bugf("ty: leftover child captures")
	}
}

func childPrefixMatchesParentProjections(parent, child *CapturedPlace) bool {
	if parent.Place.Base.Kind != PlaceUpvar || child.Place.Base.Kind != PlaceUpvar {
		base.Bugf("ty: expected capture to be an upvar")
	}
	if parent.Place.Base.Upvar.VarPath.HirId != child.Place.Base.Upvar.VarPath.HirId {
		return false
	}
	n := min(len(parent.Place.Projections), len(child.Place.Projections))
	for i := range n {
		if parent.Place.Projections[i].Kind != child.Place.Projections[i].Kind {
			return false
		}
	}
	return true
}

// RootVariableMinCaptureList maps the root variables of one closure, in
// first-capture order, to the minimal list of captured places starting at
// each (rustc RootVariableMinCaptureList, an FxIndexMap).
type RootVariableMinCaptureList struct {
	vars  []hir.HirId
	lists [][]CapturedPlace
	index map[hir.HirId]int
}

// Len returns the number of root variables.
func (l *RootVariableMinCaptureList) Len() int { return len(l.vars) }

// Get returns the captured places of root variable v.
func (l *RootVariableMinCaptureList) Get(v hir.HirId) ([]CapturedPlace, bool) {
	if i, ok := l.index[v]; ok {
		return l.lists[i], true
	}
	return nil, false
}

// Set sets the captured places of v, appending v if it is new.
func (l *RootVariableMinCaptureList) Set(v hir.HirId, places []CapturedPlace) {
	if i, ok := l.index[v]; ok {
		l.lists[i] = places
		return
	}
	if l.index == nil {
		l.index = make(map[hir.HirId]int)
	}
	l.index[v] = len(l.vars)
	l.vars = append(l.vars, v)
	l.lists = append(l.lists, places)
}

// Entries calls f for every root variable in order.
func (l *RootVariableMinCaptureList) Entries(f func(v hir.HirId, places []CapturedPlace)) {
	for i, v := range l.vars {
		f(v, l.lists[i])
	}
}

// ClosureTypeInfo is the result of the closure_typeinfo query: the flat
// list of captured places of a closure in capture order. rustc's
// user-provided signature (borrowck) and kind origin (diagnostics) are
// omitted.
type ClosureTypeInfo struct {
	Captures []*CapturedPlace
}

// UpvarArgsKind is the variant of [UpvarArgs].
type UpvarArgsKind uint8

const (
	UpvarArgsClosure UpvarArgsKind = iota
	UpvarArgsCoroutine
	UpvarArgsCoroutineClosure
)

// UpvarArgs are the generic arguments of a closure-like type, tagged with
// its kind (rustc UpvarArgs).
type UpvarArgs struct {
	Kind UpvarArgsKind
	Args GenericArgs
}

// UpvarArgsOf returns the upvar args of a closure, coroutine or
// coroutine-closure type.
func UpvarArgsOf(t *Ty) UpvarArgs {
	switch t.Kind() {
	case Closure:
		return UpvarArgs{UpvarArgsClosure, t.Args()}
	case Coroutine:
		return UpvarArgs{UpvarArgsCoroutine, t.Args()}
	case CoroutineClosure:
		return UpvarArgs{UpvarArgsCoroutineClosure, t.Args()}
	}
	base.Bugf("ty: UpvarArgsOf non-closure type %v", t)
	return UpvarArgs{}
}

// TupledUpvarsTy returns the tuple of upvar types.
func (u UpvarArgs) TupledUpvarsTy() *Ty {
	switch u.Kind {
	case UpvarArgsClosure:
		return ClosureArgs{u.Args}.TupledUpvarsTy()
	case UpvarArgsCoroutine:
		return CoroutineArgs{u.Args}.TupledUpvarsTy()
	}
	return CoroutineClosureArgs{u.Args}.TupledUpvarsTy()
}

// UpvarTys returns the upvar types.
func (u UpvarArgs) UpvarTys() []*Ty { return upvarTys(u.TupledUpvarsTy()) }

func (u UpvarArgs) String() string {
	return [...]string{"Closure", "Coroutine", "CoroutineClosure"}[u.Kind] + "(" + u.Args.String() + ")"
}
