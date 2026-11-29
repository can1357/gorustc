package ty

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
)

// TypeckResults is the result of type checking one body owner together
// with its closures and inline consts (rustc ty::TypeckResults): types of
// nodes, resolved paths and methods, adjustments, binding modes, closure
// captures and hidden types of opaques defined by the body. Every node
// table is keyed by the ItemLocalId of nodes of HirOwner.
//
// The type checker builds it single-threaded through the mutating methods
// (it also reads it while inferring), then calls [TypeckResults.Freeze];
// the typeck query returns only frozen results, which are immutable and
// safe for concurrent reads.
//
// Not ported (borrowck-, lint- or diagnostics-only in rustc): user provided
// types and sigs, rust_2024_migration_desugared_pats, closure_kind_origins,
// used_trait_imports, tainted_by_errors (invalid programs are rejected
// earlier), closure_fake_reads, coroutine_stalled_predicates,
// potentially_region_dependent_goals, closure_size_eval,
// transmutes_to_check, offloads_to_check.
type TypeckResults struct {
	// HirOwner is the owner all ItemLocalIds in the tables are relative to.
	HirOwner base.DefId

	typeDependentDefs LocalTable[TypeDependentDef]
	splattedDefs      LocalTable[SplattedDef]
	fieldIndices      LocalTable[int]
	nodeTypes         DenseLocalTable[*Ty]
	nodeArgs          DenseLocalTable[GenericArgs]
	adjustments       LocalTable[[]Adjustment]
	patBindingModes   LocalTable[hir.BindingMode]
	patAdjustments    LocalTable[[]PatAdjustment]
	skippedRefPats    LocalSet
	liberatedFnSigs   LocalTable[*FnSig]
	fruFieldTypes     LocalTable[[]*Ty]
	coercionCasts     LocalSet
	offsetOfData      LocalTable[[]OffsetOfField]

	// HiddenTypes are the hidden types of the opaque types defined by this
	// body, in the order they were recorded (rustc hidden_types, an
	// FxIndexMap). Each type is in terms of the opaque's own generics.
	HiddenTypes []OpaqueHiddenType

	// closureMinCaptures maps each closure of the body to its minimal
	// captures (rustc closure_min_captures).
	closureMinCaptures map[base.DefId]*RootVariableMinCaptureList

	frozen bool
}

// TypeDependentDef is a resolved `<T>::X` path or method call (including
// overloaded operators): rustc's (DefKind, DefId).
type TypeDependentDef struct {
	Kind  hir.DefKind
	DefId base.DefId
}

// SplattedDefKind is the variant of a [SplattedDef].
type SplattedDefKind uint8

const (
	// SplattedFnDef is a resolved FnDef call; see DefId.
	SplattedFnDef SplattedDefKind = iota
	// SplattedFnPtr is a resolved fn pointer call; see FnPtrType.
	SplattedFnPtr
)

// SplattedDef is a resolved splatted function call (rustc SplattedDef).
type SplattedDef struct {
	Kind SplattedDefKind
	// DefId is the callee of SplattedFnDef.
	DefId base.DefId
	// FnPtrType is the resolved fn pointer type of SplattedFnPtr.
	FnPtrType *Ty
	// ArgIndex is the index of the first argument in the callee's splatted
	// tuple, and of the splatted tuple argument in the caller.
	ArgIndex uint16
	// ArgCount is the number of arguments in the splatted tuple.
	ArgCount uint16
}

// OptDefId returns the callee of a SplattedFnDef.
func (s SplattedDef) OptDefId() (base.DefId, bool) {
	return s.DefId, s.Kind == SplattedFnDef
}

// OffsetOfField is one step of an `offset_of!` expression: the container
// type, the variant and the field index in it.
type OffsetOfField struct {
	Container *Ty
	Variant   int
	Field     int
}

// OpaqueHiddenType is the hidden type of an opaque type defined by a body
// (rustc DefinitionSiteHiddenType keyed by the opaque's DefId). Ty is in
// terms of the opaque's own generics.
type OpaqueHiddenType struct {
	Def  base.DefId
	Span base.Span
	Ty   *Ty
}

// DerefPatBorrowModeKind is the variant of a [DerefPatBorrowMode].
type DerefPatBorrowModeKind uint8

const (
	// DerefPatBorrow borrows the scrutinee to call Deref::deref (Mutbl
	// Immut) or DerefMut::deref_mut (Mutbl Mut).
	DerefPatBorrow DerefPatBorrowModeKind = iota
	// DerefPatBox derefs a Box with a builtin deref, without borrowing.
	DerefPatBox
)

// DerefPatBorrowMode says how a deref pattern finds the place its inner
// pattern matches on (rustc thir::DerefPatBorrowMode; defined here because
// TypeckResults computes it).
type DerefPatBorrowMode struct {
	Kind  DerefPatBorrowModeKind
	Mutbl Mutability
}

func (m DerefPatBorrowMode) String() string {
	if m.Kind == DerefPatBox {
		return "Box"
	}
	return "Borrow(" + mutDebug(m.Mutbl) + ")"
}

// NewTypeckResults returns empty results for owner.
func NewTypeckResults(owner base.DefId) *TypeckResults {
	return &TypeckResults{
		HirOwner:          owner,
		typeDependentDefs: newLocalTable[TypeDependentDef](owner),
		splattedDefs:      newLocalTable[SplattedDef](owner),
		fieldIndices:      newLocalTable[int](owner),
		nodeTypes:         newDenseLocalTable[*Ty](owner),
		nodeArgs:          newDenseLocalTable[GenericArgs](owner),
		adjustments:       newLocalTable[[]Adjustment](owner),
		patBindingModes:   newLocalTable[hir.BindingMode](owner),
		patAdjustments:    newLocalTable[[]PatAdjustment](owner),
		skippedRefPats:    LocalSet{newLocalTable[struct{}](owner)},
		liberatedFnSigs:   newLocalTable[*FnSig](owner),
		fruFieldTypes:     newLocalTable[[]*Ty](owner),
		coercionCasts:     LocalSet{newLocalTable[struct{}](owner)},
		offsetOfData:      newLocalTable[[]OffsetOfField](owner),
	}
}

// ReserveLocalIds sizes the dense tables (node types, node args) for an
// owner with n local ids (its OwnerNodes.NumNodes()), so that inserting
// never regrows them. It does nothing on tables already written to.
func (r *TypeckResults) ReserveLocalIds(n int) {
	r.mutable()
	r.nodeTypes.reserve(n)
	r.nodeArgs.reserve(n)
}

// Freeze compacts the tables and makes the results immutable. Providers of
// the typeck query must call it before returning.
func (r *TypeckResults) Freeze() {
	if r.frozen {
		return
	}
	r.typeDependentDefs.freeze()
	r.splattedDefs.freeze()
	r.fieldIndices.freeze()
	r.nodeTypes.freeze()
	r.nodeArgs.freeze()
	r.adjustments.freeze()
	r.patBindingModes.freeze()
	r.patAdjustments.freeze()
	r.skippedRefPats.t.freeze()
	r.liberatedFnSigs.freeze()
	r.fruFieldTypes.freeze()
	r.coercionCasts.t.freeze()
	r.offsetOfData.freeze()
	r.frozen = true
}

// IsFrozen reports whether Freeze was called.
func (r *TypeckResults) IsFrozen() bool { return r.frozen }

func (r *TypeckResults) mutable() {
	if r.frozen {
		base.Bugf("ty: write to frozen TypeckResults of %v", r.HirOwner)
	}
}

// ---- tables (rustc's LocalTableInContext accessors) ----

// TypeDependentDefs is the table of resolved type-relative paths and method
// calls.
func (r *TypeckResults) TypeDependentDefs() *LocalTable[TypeDependentDef] {
	return &r.typeDependentDefs
}

// SplattedDefs is the table of resolved splatted calls.
func (r *TypeckResults) SplattedDefs() *LocalTable[SplattedDef] { return &r.splattedDefs }

// FieldIndices is the table of resolved field indices of field accesses,
// struct expression fields and struct pattern fields.
func (r *TypeckResults) FieldIndices() *LocalTable[int] { return &r.fieldIndices }

// NodeTypes is the table of node types.
func (r *TypeckResults) NodeTypes() *DenseLocalTable[*Ty] { return &r.nodeTypes }

// NodeArgsTable is the table of generic args nodes were instantiated with
// (rustc node_args_mut; the reader is [TypeckResults.NodeArgs]).
func (r *TypeckResults) NodeArgsTable() *DenseLocalTable[GenericArgs] { return &r.nodeArgs }

// Adjustments is the table of expression adjustments.
func (r *TypeckResults) Adjustments() *LocalTable[[]Adjustment] { return &r.adjustments }

// PatBindingModes is the table of binding modes after match ergonomics.
func (r *TypeckResults) PatBindingModes() *LocalTable[hir.BindingMode] {
	return &r.patBindingModes
}

// PatAdjustments is the table of implicit pattern derefs; empty lists are
// not stored.
func (r *TypeckResults) PatAdjustments() *LocalTable[[]PatAdjustment] { return &r.patAdjustments }

// SkippedRefPats is the set of reference patterns matching a reference
// inserted by match ergonomics.
func (r *TypeckResults) SkippedRefPats() *LocalSet { return &r.skippedRefPats }

// LiberatedFnSigs is the table of liberated signatures of fns and closures
// (keyed by the body owner's node), with opaque types of the signature
// replaced by their hidden types.
func (r *TypeckResults) LiberatedFnSigs() *LocalTable[*FnSig] { return &r.liberatedFnSigs }

// FruFieldTypes is the table of normalized field types of functional
// record update expressions.
func (r *TypeckResults) FruFieldTypes() *LocalTable[[]*Ty] { return &r.fruFieldTypes }

// CoercionCasts is the set of `as` casts that are coercions.
func (r *TypeckResults) CoercionCasts() *LocalSet { return &r.coercionCasts }

// OffsetOfData is the table of container types and field indices of
// `offset_of!` expressions.
func (r *TypeckResults) OffsetOfData() *LocalTable[[]OffsetOfField] { return &r.offsetOfData }

// ---- readers ----

// QPathRes returns the final resolution of a QPath in an expression or
// pattern node id.
func (r *TypeckResults) QPathRes(qpath hir.QPath, id hir.HirId) hir.Res {
	switch q := qpath.(type) {
	case *hir.QPathResolved:
		return q.Path.Res
	case *hir.QPathTypeRelative:
		if d, ok := r.TypeDependentDef(id); ok {
			return hir.DefRes(d.Kind, d.DefId)
		}
		return hir.ErrRes
	}
	base.Bugf("ty: unexpected QPath %T", qpath)
	return hir.ErrRes
}

// TypeDependentDef returns the resolution of a type-relative path or
// method call node.
func (r *TypeckResults) TypeDependentDef(id hir.HirId) (TypeDependentDef, bool) {
	return r.typeDependentDefs.Get(id)
}

// TypeDependentDefId returns the DefId a type-relative path or method call
// node resolved to.
func (r *TypeckResults) TypeDependentDefId(id hir.HirId) (base.DefId, bool) {
	d, ok := r.typeDependentDefs.Get(id)
	return d.DefId, ok
}

// SplattedDef returns the resolution of a splatted call node.
func (r *TypeckResults) SplattedDef(id hir.HirId) (SplattedDef, bool) {
	return r.splattedDefs.Get(id)
}

// FieldIndex returns the field index of a field node; it is an internal
// compiler error if there is none.
func (r *TypeckResults) FieldIndex(id hir.HirId) int {
	i, ok := r.fieldIndices.Get(id)
	if !ok {
		base.Bugf("ty: no index for a field %v", id)
	}
	return i
}

// OptFieldIndex returns the field index of a field node.
func (r *TypeckResults) OptFieldIndex(id hir.HirId) (int, bool) { return r.fieldIndices.Get(id) }

// NodeType returns the type of node id; it is an internal compiler error if
// there is none.
func (r *TypeckResults) NodeType(id hir.HirId) *Ty {
	t, ok := r.nodeTypes.Get(id)
	if !ok {
		base.Bugf("ty: node_type: no type for node %v", id)
	}
	return t
}

// NodeTypeOpt returns the type of node id, nil if none.
func (r *TypeckResults) NodeTypeOpt(id hir.HirId) *Ty {
	t, _ := r.nodeTypes.Get(id)
	return t
}

// NodeArgs returns the generic args node id was instantiated with (empty
// if none).
func (r *TypeckResults) NodeArgs(id hir.HirId) GenericArgs {
	a, _ := r.nodeArgs.Get(id)
	return a
}

// NodeArgsOpt returns the generic args of node id if recorded.
func (r *TypeckResults) NodeArgsOpt(id hir.HirId) (GenericArgs, bool) { return r.nodeArgs.Get(id) }

// PatTy returns the type of a pattern (before pattern adjustments).
func (r *TypeckResults) PatTy(p *hir.Pat) *Ty { return r.NodeType(p.HirId) }

// ExprTy returns the type of an expression before adjustments.
func (r *TypeckResults) ExprTy(e *hir.Expr) *Ty { return r.NodeType(e.HirId) }

// ExprTyOpt returns the type of an expression before adjustments, nil if
// none.
func (r *TypeckResults) ExprTyOpt(e *hir.Expr) *Ty { return r.NodeTypeOpt(e.HirId) }

// ExprAdjustments returns the adjustments of an expression (nil if none).
func (r *TypeckResults) ExprAdjustments(e *hir.Expr) []Adjustment {
	a, _ := r.adjustments.Get(e.HirId)
	return a
}

// ExprTyAdjusted returns the type of an expression after its adjustments.
func (r *TypeckResults) ExprTyAdjusted(e *hir.Expr) *Ty {
	if a := r.ExprAdjustments(e); len(a) > 0 {
		return a[len(a)-1].Target
	}
	return r.ExprTy(e)
}

// ExprTyAdjustedOpt is ExprTyAdjusted returning nil when the expression has
// no type.
func (r *TypeckResults) ExprTyAdjustedOpt(e *hir.Expr) *Ty {
	if a := r.ExprAdjustments(e); len(a) > 0 {
		return a[len(a)-1].Target
	}
	return r.ExprTyOpt(e)
}

// IsMethodCall reports whether e is a method call or overloaded operator
// (it has a type-dependent def that is an associated fn and is not a
// path).
func (r *TypeckResults) IsMethodCall(e *hir.Expr) bool {
	if _, ok := e.Kind.(*hir.ExprPath); ok {
		return false
	}
	d, ok := r.typeDependentDefs.Get(e.HirId)
	return ok && d.Kind.Tag == base.DefAssocFn
}

// IsSplattedCall reports whether e is a resolved splatted call.
func (r *TypeckResults) IsSplattedCall(e *hir.Expr) bool {
	_, ok := r.splattedDefs.Get(e.HirId)
	return ok
}

// ExtractBindingMode returns the binding mode of a PatBinding node after
// match ergonomics; it is an internal compiler error if there is none.
func (r *TypeckResults) ExtractBindingMode(id hir.HirId, sp base.Span) hir.BindingMode {
	m, ok := r.patBindingModes.Get(id)
	if !ok {
		base.Bugf("ty: missing binding mode for %v at %v", id, sp)
	}
	return m
}

// PatHasRefMutBinding reports whether p recursively contains a `ref mut`
// binding after match ergonomics.
func (r *TypeckResults) PatHasRefMutBinding(p *hir.Pat) bool {
	has := false
	p.Walk(func(q *hir.Pat) bool {
		if b, ok := q.Kind.(*hir.PatBinding); ok {
			if m, ok := r.patBindingModes.Get(b.VarHirId); ok && m.ByRef.Yes && m.ByRef.Mutability == hir.Mut {
				has = true
				return false
			}
		}
		return true
	})
	return has
}

// DerefPatBorrowMode says how a deref pattern with inner pattern inner
// matching a pointerTy scrutinee finds its place: a builtin deref for
// boxes, otherwise a Deref/DerefMut call depending on whether inner binds
// by `ref mut`.
func (r *TypeckResults) DerefPatBorrowMode(pointerTy *Ty, inner *hir.Pat) DerefPatBorrowMode {
	if pointerTy.IsBox() {
		return DerefPatBorrowMode{Kind: DerefPatBox}
	}
	m := Immut
	if r.PatHasRefMutBinding(inner) {
		m = Mut
	}
	return DerefPatBorrowMode{Kind: DerefPatBorrow, Mutbl: m}
}

// IsCoercionCast reports whether the cast expression id is a coercion.
func (r *TypeckResults) IsCoercionCast(id hir.HirId) bool { return r.coercionCasts.Contains(id) }

// HiddenType returns the hidden type of opaque def recorded by this body.
func (r *TypeckResults) HiddenType(def base.DefId) (OpaqueHiddenType, bool) {
	for _, h := range r.HiddenTypes {
		if h.Def == def {
			return h, true
		}
	}
	return OpaqueHiddenType{}, false
}

// ClosureMinCaptures returns the minimal captures of closure, nil if the
// closure captures nothing.
func (r *TypeckResults) ClosureMinCaptures(closure base.DefId) *RootVariableMinCaptureList {
	return r.closureMinCaptures[closure]
}

// ClosureMinCapturesFlattened returns every captured place of closure in
// capture order (root variables in first-capture order, then each
// variable's places).
func (r *TypeckResults) ClosureMinCapturesFlattened(closure base.DefId) []*CapturedPlace {
	l := r.closureMinCaptures[closure]
	if l == nil {
		return nil
	}
	var out []*CapturedPlace
	for i := range l.lists {
		for j := range l.lists[i] {
			out = append(out, &l.lists[i][j])
		}
	}
	return out
}

// ClosuresWithCaptures returns the closures that have capture entries, in
// DefId order.
func (r *TypeckResults) ClosuresWithCaptures() []base.DefId {
	out := make([]base.DefId, 0, len(r.closureMinCaptures))
	for d := range r.closureMinCaptures {
		out = append(out, d)
	}
	sortDefIds(out)
	return out
}

// ---- builder ----

// SetClosureMinCaptures records the minimal captures of closure. The list
// must not be modified once the results are frozen.
func (r *TypeckResults) SetClosureMinCaptures(closure base.DefId, l *RootVariableMinCaptureList) {
	r.mutable()
	if r.closureMinCaptures == nil {
		r.closureMinCaptures = make(map[base.DefId]*RootVariableMinCaptureList)
	}
	r.closureMinCaptures[closure] = l
}

// AddHiddenType records (or replaces) the hidden type of opaque h.Def.
func (r *TypeckResults) AddHiddenType(h OpaqueHiddenType) {
	r.mutable()
	for i := range r.HiddenTypes {
		if r.HiddenTypes[i].Def == h.Def {
			r.HiddenTypes[i] = h
			return
		}
	}
	r.HiddenTypes = append(r.HiddenTypes, h)
}

// SetCoercionCast marks the cast expression id as a coercion.
func (r *TypeckResults) SetCoercionCast(id hir.ItemLocalId) {
	r.coercionCasts.Insert(hir.HirId{Owner: r.HirOwner, Local: id})
}
