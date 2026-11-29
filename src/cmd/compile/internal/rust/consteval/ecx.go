package consteval

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// Ecx is an interpreter without a call stack for MIR optimizations (rustc
// InterpCx<DummyMachine>, used by GVN, DataflowConstProp and
// JumpThreading). It evaluates constants and operations on values; local
// memory it allocates lives until the Ecx is dropped. An Ecx is used by
// one goroutine.
//
// Every fallible method reports failure with ok=false instead of an error
// (rustc .discard_err()): undefined behavior, too-generic values and
// operations the interpreter does not support all just stop the fold.
// Broken invariants (base.Bugf) still panic.
type Ecx struct{ ecx *interp }

// NewEcx returns an interpreter for values of a body checked in env
// (rustc InterpCx::new(tcx, DUMMY_SP, env, DummyMachine)).
func NewEcx(tcx *middle.Ctxt, env ty.TypingEnv) *Ecx {
	return &Ecx{ecx: newInterp(tcx, env, base.Span{}, false)}
}

// try runs f, reporting whether it completed without an interpreter error
// or an Unsupported report.
func (e *Ecx) try(f func()) (ok bool) {
	defer func() {
		if r := recover(); r != nil {
			switch x := r.(type) {
			case *interpError:
			case *base.ICE:
				if !x.Unsupported {
					panic(r)
				}
			default:
				panic(r)
			}
			ok = false
		}
	}()
	f()
	return true
}

// TypingEnv returns the environment of e.
func (e *Ecx) TypingEnv() ty.TypingEnv { return e.ecx.env }

// ImmediateKind is the variant of an [Immediate].
type ImmediateKind uint8

const (
	// ImmUninit is an uninitialized value (the value of every ZST).
	ImmUninit ImmediateKind = iota
	// ImmScalar is one scalar.
	ImmScalar
	// ImmScalarPair is two scalars.
	ImmScalarPair
)

// Immediate is a value outside of memory (rustc Immediate).
type Immediate struct {
	Kind ImmediateKind
	A, B mir.Scalar
}

func exportImm(imm immediate) Immediate {
	return Immediate{Kind: ImmediateKind(imm.kind), A: imm.a, B: imm.b}
}

func (imm Immediate) internal() immediate {
	return immediate{kind: immKind(imm.Kind), a: imm.A, b: imm.B}
}

// NewPointerWithMeta returns the (wide, if hasMeta) pointer value ptr with
// metadata meta (rustc Immediate::new_pointer_with_meta).
func NewPointerWithMeta(ptr mir.Pointer, meta mir.Scalar, hasMeta bool) Immediate {
	if hasMeta {
		return Immediate{Kind: ImmScalarPair, A: ptrScalar(ptr), B: meta}
	}
	return Immediate{Kind: ImmScalar, A: ptrScalar(ptr)}
}

// OpTy is an operand: an immediate or a place in memory, with its layout
// (rustc OpTy; an OpTy holding an immediate is rustc's ImmTy).
type OpTy struct{ op opTy }

// Layout returns the layout of o.
func (o OpTy) Layout() layout.TyAndLayout { return o.op.lay }

// IsImmediateUninit reports an uninitialized immediate (rustc
// is_immediate_uninit).
func (o OpTy) IsImmediateUninit() bool { return o.op.isImm && o.op.imm.kind == immUninit }

// AsImmediate returns the immediate of o, if it is one (rustc
// as_mplace_or_imm Right).
func (o OpTy) AsImmediate() (Immediate, bool) {
	if !o.op.isImm {
		return Immediate{}, false
	}
	return exportImm(o.op.imm), true
}

// AsMPlace returns the place of o, if it is in memory (rustc
// as_mplace_or_imm Left).
func (o OpTy) AsMPlace() (MPlaceTy, bool) {
	if o.op.isImm {
		return MPlaceTy{}, false
	}
	return MPlaceTy{mp: o.op.mp, lay: o.op.lay}, true
}

// ImmTyFromImmediate returns imm with layout l (rustc ImmTy::from_immediate).
func ImmTyFromImmediate(imm Immediate, l layout.TyAndLayout) OpTy {
	return OpTy{immOp(imm.internal(), l)}
}

// ImmTyFromScalar returns scalar s with layout l (rustc ImmTy::from_scalar).
func ImmTyFromScalar(s mir.Scalar, l layout.TyAndLayout) OpTy { return OpTy{scalarOp(s, l)} }

// ImmTyFromScalarInt returns integer s with layout l (rustc
// ImmTy::from_scalar_int).
func ImmTyFromScalarInt(s ty.ScalarInt, l layout.TyAndLayout) OpTy {
	return OpTy{scalarOp(scalarFromInt(s), l)}
}

// ImmTyFromUint returns v truncated to the size of l (rustc
// ImmTy::from_uint).
func ImmTyFromUint(v base.Uint128, l layout.TyAndLayout) OpTy {
	return OpTy{scalarOp(scalarFromUint(v.Truncate(uint(l.Size)*8), uint64(l.Size)), l)}
}

// ImmTyFromInt returns v truncated to the size of l (rustc
// ImmTy::from_int).
func ImmTyFromInt(v int64, l layout.TyAndLayout) OpTy {
	return ImmTyFromUint(base.U128FromI64(v), l)
}

// ImmTyUninit returns the uninitialized value of l (rustc ImmTy::uninit).
func ImmTyUninit(l layout.TyAndLayout) OpTy { return OpTy{immOp(immediate{}, l)} }

// MPlaceTy is a place in memory with its layout (rustc MPlaceTy).
type MPlaceTy struct {
	mp  mplace
	lay layout.TyAndLayout
}

// Layout returns the layout of m.
func (m MPlaceTy) Layout() layout.TyAndLayout { return m.lay }

// Ptr returns the address of m.
func (m MPlaceTy) Ptr() mir.Pointer { return m.mp.ptr }

// Meta returns the metadata of an unsized place.
func (m MPlaceTy) Meta() (mir.Scalar, bool) { return m.mp.meta, m.mp.hasMeta }

// ToOp returns m as an operand.
func (m MPlaceTy) ToOp() OpTy { return OpTy{memOp(m.mp, m.lay)} }

// ToRef returns the pointer to m (rustc MPlaceTy::to_ref).
func (m MPlaceTy) ToRef() Immediate { return exportImm(m.mp.toRef()) }

// LayoutOf returns the layout of t (rustc layout_of).
func (e *Ecx) LayoutOf(t *ty.Ty) (l layout.TyAndLayout, ok bool) {
	ok = e.try(func() { l = e.ecx.layoutOf(t) })
	return
}

// EvalMirConstant evaluates c as it is (rustc eval_mir_constant(c,
// DUMMY_SP, None)); generic constants fail.
func (e *Ecx) EvalMirConstant(c mir.Const) (o OpTy, ok bool) {
	ok = e.try(func() { o.op = e.ecx.evalMirConst(nil, c, base.Span{}) })
	return
}

// Allocate returns a fresh uninitialized stack allocation for a value of
// sized layout l (rustc allocate(l, MemoryKind::Stack)).
func (e *Ecx) Allocate(l layout.TyAndLayout) (m MPlaceTy, ok bool) {
	if l.IsUnsized() {
		return MPlaceTy{}, false
	}
	ok = e.try(func() {
		m = MPlaceTy{mp: mplace{ptr: e.ecx.allocate(uint64(l.Size), l.Align.Bytes(), memStack)}, lay: l}
	})
	return
}

// AllocMarkImmutable makes the local allocation id read-only (rustc
// alloc_mark_immutable).
func (e *Ecx) AllocMarkImmutable(id mir.AllocId) bool {
	a := e.ecx.mem.allocs[id]
	if a == nil {
		return false
	}
	a.readOnly, a.mut = true, ty.Immut
	return true
}

// Project applies one projection to an operand (rustc project). Index
// projections need a frame and must not be passed.
func (e *Ecx) Project(o OpTy, elem mir.PlaceElem) (r OpTy, ok bool) {
	if elem.Kind == mir.ProjIndex {
		base.Bugf("consteval: Ecx.Project with an Index projection")
	}
	ok = e.try(func() { r.op = e.ecx.projectOp(o.op, elem) })
	return
}

// ProjectPlace applies one projection to a place (rustc project on an
// MPlaceTy).
func (e *Ecx) ProjectPlace(m MPlaceTy, elem mir.PlaceElem) (MPlaceTy, bool) {
	r, ok := e.Project(m.ToOp(), elem)
	if !ok {
		return MPlaceTy{}, false
	}
	return MPlaceTy{mp: r.op.mp, lay: r.op.lay}, true
}

// ProjectField projects o to field i (rustc project_field).
func (e *Ecx) ProjectField(o OpTy, i mir.FieldIdx) (OpTy, bool) {
	return e.Project(o, mir.PlaceElem{Kind: mir.ProjField, Index: uint32(i)})
}

// ProjectDowncast projects o to variant v (rustc project_downcast).
func (e *Ecx) ProjectDowncast(o OpTy, v mir.VariantIdx) (OpTy, bool) {
	return e.Project(o, mir.PlaceElem{Kind: mir.ProjDowncast, Index: uint32(v)})
}

// ProjectFieldPlace is ProjectField on a place.
func (e *Ecx) ProjectFieldPlace(m MPlaceTy, i mir.FieldIdx) (MPlaceTy, bool) {
	return e.ProjectPlace(m, mir.PlaceElem{Kind: mir.ProjField, Index: uint32(i)})
}

// ProjectDowncastPlace is ProjectDowncast on a place.
func (e *Ecx) ProjectDowncastPlace(m MPlaceTy, v mir.VariantIdx) (MPlaceTy, bool) {
	return e.ProjectPlace(m, mir.PlaceElem{Kind: mir.ProjDowncast, Index: uint32(v)})
}

// DerefPointer returns the place the pointer value o points to (rustc
// deref_pointer).
func (e *Ecx) DerefPointer(o OpTy) (m MPlaceTy, ok bool) {
	ok = e.try(func() { m.mp, m.lay = e.ecx.deref(o.op) })
	return
}

// Len returns the length of an array, slice or str operand (rustc
// OpTy::len).
func (e *Ecx) Len(o OpTy) (n uint64, ok bool) {
	if o.op.isImm {
		if o.op.lay.IsUnsized() || o.op.lay.Ty.Kind() != ty.Array {
			return 0, false
		}
		return o.op.lay.Fields.Count, true
	}
	ok = e.try(func() { n = e.ecx.lenOf(o.op.mp, o.op.lay) })
	return
}

// ReadImmediateRaw returns o as an immediate; ok is false if o is in
// memory with a layout values of which are not immediates, or on error
// (rustc read_immediate_raw).
func (e *Ecx) ReadImmediateRaw(o OpTy) (imm Immediate, ok bool) {
	if o.op.isImm {
		return exportImm(o.op.imm), true
	}
	if !isImmLayout(o.op.lay) {
		return Immediate{}, false
	}
	ok = e.try(func() { imm = exportImm(e.ecx.readImmFromMem(o.op.mp, o.op.lay)) })
	return
}

// ReadImmediate returns o as an initialized immediate of Scalar or
// ScalarPair layout (rustc read_immediate).
func (e *Ecx) ReadImmediate(o OpTy) (OpTy, bool) {
	switch o.op.lay.BackendRepr.Kind {
	case layout.ReprScalar, layout.ReprScalarPair:
	default:
		return OpTy{}, false
	}
	imm, ok := e.ReadImmediateRaw(o)
	if !ok || imm.Kind == ImmUninit {
		return OpTy{}, false
	}
	return OpTy{immOp(imm.internal(), o.op.lay)}, true
}

// ReadScalar returns the scalar of o (rustc read_scalar).
func (e *Ecx) ReadScalar(o OpTy) (s mir.Scalar, ok bool) {
	ok = e.try(func() { s = e.ecx.readScalarOp(o.op) })
	return
}

// ReadPointer returns the pointer of o (rustc read_pointer).
func (e *Ecx) ReadPointer(o OpTy) (p mir.Pointer, ok bool) {
	ok = e.try(func() { p = e.ecx.readPointer(o.op) })
	return
}

// ReadTargetUsize returns the usize of o (rustc read_target_usize).
func (e *Ecx) ReadTargetUsize(o OpTy) (v uint64, ok bool) {
	ok = e.try(func() { v = e.ecx.readUsize(o.op) })
	return
}

// ReadDiscriminant returns the variant of o (rustc read_discriminant).
func (e *Ecx) ReadDiscriminant(o OpTy) (v mir.VariantIdx, ok bool) {
	ok = e.try(func() { v = e.ecx.readDiscriminant(o.op) })
	return
}

// DiscriminantForVariant returns the discriminant value of variant v of t
// (rustc discriminant_for_variant).
func (e *Ecx) DiscriminantForVariant(t *ty.Ty, v mir.VariantIdx) (o OpTy, ok bool) {
	ok = e.try(func() {
		s := e.ecx.discriminantForVariant(t, v)
		o.op = scalarOp(s, e.ecx.layoutOf(e.ecx.tcx.DiscriminantTy(t)))
	})
	return
}

// UnaryOp applies op to v (rustc unary_op).
func (e *Ecx) UnaryOp(op mir.UnOp, v OpTy) (r OpTy, ok bool) {
	ok = e.try(func() {
		imm := e.ecx.unaryOp(op, v.op)
		r.op = immOp(imm, e.ecx.layoutOf(mirutil.UnOpTy(e.ecx.tcx, op, v.op.lay.Ty)))
	})
	return
}

// BinaryOp applies op to l and r; overflowing ops return the (value,
// overflowed) pair (rustc binary_op).
func (e *Ecx) BinaryOp(op mir.BinOp, l, r OpTy) (res OpTy, ok bool) {
	ok = e.try(func() {
		imm := e.ecx.binaryOp(op, l.op, r.op)
		res.op = immOp(imm, e.ecx.layoutOf(mirutil.BinOpTy(e.ecx.tcx, op, l.op.lay.Ty, r.op.lay.Ty)))
	})
	return
}

// IntToIntOrFloat casts an integer, bool or char to the integer, float or
// char layout to (rustc int_to_int_or_float).
func (e *Ecx) IntToIntOrFloat(v OpTy, to layout.TyAndLayout) (r OpTy, ok bool) {
	ok = e.try(func() {
		r.op = scalarOp(e.ecx.castFromIntLike(e.ecx.readScalarOp(v.op), v.op.lay, to.Ty), to)
	})
	return
}

// FloatToFloatOrInt casts a float to the float or integer layout to (rustc
// float_to_float_or_int).
func (e *Ecx) FloatToFloatOrInt(v OpTy, to layout.TyAndLayout) (r OpTy, ok bool) {
	ok = e.try(func() {
		r.op = scalarOp(e.ecx.castFromFloat(e.ecx.readIntOp(v.op), v.op.lay.Ty.FloatTy(), to.Ty), to)
	})
	return
}

// PtrToPtr casts a pointer to the pointer layout to (rustc ptr_to_ptr).
func (e *Ecx) PtrToPtr(v OpTy, to layout.TyAndLayout) (r OpTy, ok bool) {
	ok = e.try(func() { r.op = immOp(e.ecx.ptrToPtr(v.op, to), to) })
	return
}

// UnsizeInto writes the unsizing coercion of src to layout cast into dst
// (rustc unsize_into).
func (e *Ecx) UnsizeInto(src OpTy, cast layout.TyAndLayout, dst MPlaceTy) bool {
	return e.try(func() { e.ecx.unsizeInto(src.op, cast, memPlace(dst.mp, dst.lay)) })
}

// Offset returns the part of o at offset off viewed with layout l (rustc
// OpTy::offset); for immediates only the projections ImmTy::offset
// supports (equal sizes, or a scalar of a scalar pair).
func (e *Ecx) Offset(o OpTy, off uint64, l layout.TyAndLayout) (r OpTy, ok bool) {
	if !o.op.isImm {
		return OpTy{memOp(mplace{ptr: wrappingOffset(o.op.mp.ptr, off)}, l)}, true
	}
	ok = e.try(func() { r.op = immOp(immOffset(o.op.imm, o.op.lay, off, l), l) })
	return
}

// CopyOp copies src into dst, which have the same size (rustc copy_op).
func (e *Ecx) CopyOp(src OpTy, dst MPlaceTy) bool {
	return e.try(func() { e.ecx.copyOp(src.op, memPlace(dst.mp, dst.lay)) })
}

// WriteImmediate stores imm laid out as dst's layout into dst (rustc
// write_immediate).
func (e *Ecx) WriteImmediate(imm Immediate, dst MPlaceTy) bool {
	return e.try(func() { e.ecx.writeImmToMem(imm.internal(), dst.mp, dst.lay) })
}

// WriteDiscriminant sets the tag of dst to variant v (rustc
// write_discriminant).
func (e *Ecx) WriteDiscriminant(v mir.VariantIdx, dst MPlaceTy) bool {
	return e.try(func() { e.ecx.writeDiscriminant(v, memPlace(dst.mp, dst.lay)) })
}

// PtrTryGetAllocId returns the allocation and offset p points into; ok is
// false for pointers without provenance (rustc ptr_try_get_alloc_id).
func (e *Ecx) PtrTryGetAllocId(p mir.Pointer) (mir.AllocId, uint64, bool) {
	if p.Prov == 0 {
		return 0, 0, false
	}
	return p.Prov.AllocId(), p.Offset, true
}

// HasProvenanceInAlloc reports whether allocation id holds any pointer
// (rustc has_provenance_in_alloc).
func (e *Ecx) HasProvenanceInAlloc(id mir.AllocId) (has bool, ok bool) {
	ok = e.try(func() {
		a := e.ecx.getAlloc(id, false)
		has = !a.prov.IsEmpty()
	})
	return
}

// InternConstAllocForConstprop moves local allocation id, which must not
// hold pointers, to the global allocation table as immutable memory under
// the same id; global allocations are left alone (rustc
// intern_const_alloc_for_constprop).
func (e *Ecx) InternConstAllocForConstprop(id mir.AllocId) bool {
	if _, local := e.ecx.mem.allocs[id]; !local {
		return true
	}
	return e.try(func() {
		var todo []mir.AllocId
		e.ecx.internTake(id, ty.Immut, true, &todo)
		if len(todo) != 0 {
			base.Bugf("consteval: InternConstAllocForConstprop of %v, which holds pointers", id)
		}
	})
}

// InternWithTempAlloc allocates memory for a value of layout l, lets f
// fill it, and interns it as immutable global memory; f may only store
// pointers to global allocations (rustc intern_with_temp_alloc).
func (e *Ecx) InternWithTempAlloc(l layout.TyAndLayout, f func(dst MPlaceTy) bool) (mir.AllocId, bool) {
	dst, ok := e.Allocate(l)
	if !ok || !f(dst) {
		return 0, false
	}
	id := dst.mp.ptr.Prov.AllocId()
	ok = e.try(func() {
		var todo []mir.AllocId
		e.ecx.internTake(id, ty.Immut, true, &todo)
		for _, p := range todo {
			if _, local := e.ecx.mem.allocs[p]; local {
				base.Bugf("consteval: InternWithTempAlloc of %v, which points to local memory", id)
			}
		}
	})
	return id, ok
}
