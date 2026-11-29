package mirxform

// Port of rustc_mir_transform/src/gvn.rs: global value numbering.
//
// Every SSA local and every rvalue/operand gets a symbolic value (a
// vnIndex interning a vnValue and its type). A computation whose value is
// a constant is replaced by the constant; one whose value is held by an
// SSA local whose definition dominates it is replaced by a copy of that
// local. References get a unique provenance each, so borrows are never
// merged, but all derefs of an immutable reference to a Freeze type are
// one value. Constants are folded with the const-eval interpreter
// (consteval.Ecx, rustc InterpCx<DummyMachine>); evaluated constants
// containing pointers are never written back to MIR.

import (
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/consteval"
	"cmd/compile/internal/rust/dataflow"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// passGVN is rustc's GVN pass.
var passGVN = &pass{name: "GVN", run: gvn, policy: mirOptLevelAtLeast(2)}

func gvn(tcx *middle.Ctxt, body *mir.Body) {
	env := bodyTypingEnv(tcx, body)
	ssa := newSsaLocals(tcx, body, env)
	st := newVnState(tcx, body, env, ssa)
	for i := 1; i <= body.ArgCount; i++ {
		if l := mir.Local(i); ssa.isSsa(l) {
			st.assign(l, st.newArgument(body.LocalDecls[l].Ty))
		}
	}
	for _, bb := range body.BasicBlocks.ReversePostorder() {
		mir.WalkBasicBlockMut(st, body, bb)
	}

	// With storage markers emitted, keep the markers of reused locals
	// unless a reused local may be uninitialized at one of its uses.
	storageToRemove := st.reusedLocals
	if emitLifetimeMarkers(tcx.Crate(body.Source.DefId().Krate)) {
		c := &gvnStorageChecker{reused: st.reusedLocals, storageToRemove: dataflow.NewDenseBitSet[mir.Local](len(body.LocalDecls)), maybeUninit: maybeUninitCursor(body)}
		for _, bb := range mir.Preorder(&body.BasicBlocks) {
			mir.WalkBasicBlock(c, body, bb)
		}
		storageToRemove = c.storageToRemove
	}
	mir.WalkBodyMutPreservesCfg(&gvnStorageRemover{reused: st.reusedLocals, storageToRemove: storageToRemove}, body)
}

// vnEval is the memoized evaluation of a value: state 0 = not computed,
// 1 = failed, 2 = op.
type vnEval struct {
	state uint8
	op    consteval.OpTy
}

// vnState is rustc VnState.
type vnState struct {
	mir.MutVisitorBase
	tcx         *middle.Ctxt
	env         ty.TypingEnv
	ecx         *consteval.Ecx
	decls       []mir.LocalDecl
	isCoroutine bool
	// locals is the value of each SSA local (noVn if unknown).
	locals []vnIndex
	// revLocals are the SSA locals holding each value.
	revLocals    [][]mir.Local
	values       *valueSet
	evaluated    []vnEval
	ssa          *ssaLocals
	doms         *mir.Dominators
	reusedLocals *dataflow.DenseBitSet[mir.Local]
}

func newVnState(tcx *middle.Ctxt, body *mir.Body, env ty.TypingEnv, ssa *ssaLocals) *vnState {
	// Estimate 2 values per statement and 4 per terminator.
	n := 4 * body.BasicBlocks.Len()
	for _, d := range body.BasicBlocks.All() {
		n += 2 * len(d.Statements)
	}
	locals := make([]vnIndex, len(body.LocalDecls))
	for i := range locals {
		locals[i] = noVn
	}
	return &vnState{
		tcx:          tcx,
		env:          env,
		ecx:          consteval.NewEcx(tcx, env),
		decls:        body.LocalDecls,
		isCoroutine:  body.Coroutine != nil,
		locals:       locals,
		revLocals:    make([][]mir.Local, 0, n),
		values:       newValueSet(n),
		evaluated:    make([]vnEval, 0, n),
		ssa:          ssa,
		doms:         body.BasicBlocks.Dominators(),
		reusedLocals: dataflow.NewDenseBitSet[mir.Local](len(body.LocalDecls)),
	}
}

func (s *vnState) insertUnique(t *ty.Ty, v vnValue) vnIndex {
	idx := s.values.insertUnique(t, v)
	s.evaluated = append(s.evaluated, vnEval{})
	s.revLocals = append(s.revLocals, nil)
	return idx
}

func (s *vnState) insert(t *ty.Ty, v vnValue) vnIndex {
	idx, isNew := s.values.insert(t, v)
	if isNew {
		s.evaluated = append(s.evaluated, vnEval{})
		s.revLocals = append(s.revLocals, nil)
	}
	return idx
}

// newOpaque returns a fresh value distinct from all others.
func (s *vnState) newOpaque(t *ty.Ty) vnIndex {
	idx := s.insertUnique(t, vnValue{vnKey: vnKey{kind: vnOpaque}})
	s.evaluated[idx].state = 1
	return idx
}

func (s *vnState) newArgument(t *ty.Ty) vnIndex {
	idx := s.insertUnique(t, vnValue{vnKey: vnKey{kind: vnArgument}})
	s.evaluated[idx].state = 1
	return idx
}

// newPointer returns a fresh address of place, if its base is known.
func (s *vnState) newPointer(place mir.Place, kind uint8) vnIndex {
	pty := mirutil.PlaceTyOf(s.tcx, s.decls, place).Ty
	var t *ty.Ty
	switch kind {
	case addrRefShared:
		t = ty.NewRef(pty, ty.Immut)
	case addrRefMut:
		t = ty.NewRef(pty, ty.Mut)
	case addrRawMut:
		t = ty.NewPtr(pty, ty.Mut)
	default:
		t = ty.NewPtr(pty, ty.Immut)
	}
	elems := place.Projection.Slice()
	v := vnValue{vnKey: vnKey{kind: vnAddress, op: kind}}
	switch {
	case place.IsIndirectFirstProjection():
		b := s.locals[place.Local]
		if b == noVn {
			return noVn
		}
		v.addrDeref, v.a = true, b
		elems = elems[1:]
	case s.ssa.isSsa(place.Local):
		v.idx = uint32(place.Local)
	default:
		return noVn
	}
	// Indices were made constant by simplifyPlaceProjection if possible.
	proj := make([]vnElem, len(elems))
	for i, e := range elems {
		vn := noVn
		if e.Kind == mir.ProjIndex {
			if vn = s.locals[e.Local]; vn == noVn {
				return noVn
			}
		}
		proj[i] = vnElemOf(e, vn, true)
	}
	v.proj = proj
	return s.insertUnique(t, v)
}

// isDeterministic reports whether every evaluation of c in one body gives
// the same value, pointer identity included (rustc is_deterministic):
// valtrees and unevaluated constants may create fresh allocations.
func isDeterministic(c mir.Const) bool {
	if c.Type().IsPrimitive() {
		return true
	}
	return c.Kind == mir.ConstVal
}

func (s *vnState) insertConstant(c mir.Const) vnIndex {
	if isDeterministic(c) {
		return s.insert(c.Type(), vnValue{vnKey: vnKey{kind: vnConstant, konst: c}})
	}
	return s.insertUnique(c.Type(), vnValue{vnKey: vnKey{kind: vnConstant, konst: c, op: 1}})
}

func (s *vnState) get(i vnIndex) *vnValue { return &s.values.values[i] }
func (s *vnState) ty(i vnIndex) *ty.Ty    { return s.values.types[i] }

// assign records that SSA local l holds v.
func (s *vnState) assign(l mir.Local, v vnIndex) {
	s.locals[l] = v
	s.revLocals[v] = append(s.revLocals[v], l)
}

func (s *vnState) insertBool(b bool) vnIndex {
	return s.insert(ty.Types.Bool, vnValue{vnKey: vnKey{kind: vnConstant, konst: mir.BoolConst(b)}})
}

func (s *vnState) insertScalar(t *ty.Ty, sc mir.Scalar) vnIndex {
	return s.insert(t, vnValue{vnKey: vnKey{kind: vnConstant, konst: mir.ScalarConst(sc, t)}})
}

func (s *vnState) insertTuple(t *ty.Ty, vs []vnIndex) vnIndex {
	return s.insert(t, vnValue{vnKey: vnKey{kind: vnAggregate}, list: vs})
}

// isUniqueConstant reports whether v is a non-deterministic constant.
func isUniqueConstant(v *vnValue) bool { return v.kind == vnConstant && v.op == 1 }

// dereferenceAddress returns the value read through an address (rustc
// dereference_address).
func (s *vnState) dereferenceAddress(v *vnValue) vnIndex {
	var pt mirutil.PlaceTy
	var value vnIndex
	if v.addrDeref {
		pt = mirutil.PlaceTyFromTy(s.ty(v.a))
		var ok bool
		if pt, value, ok = s.project(pt, v.a, vnElem{kind: mir.ProjDeref}); !ok {
			return noVn
		}
	} else {
		if value = s.locals[v.idx]; value == noVn {
			return noVn
		}
		pt = mirutil.PlaceTyFromTy(s.ty(value))
	}
	for _, e := range v.proj {
		var ok bool
		if pt, value, ok = s.project(pt, value, e); !ok {
			return noVn
		}
	}
	return value
}

// refMutability is rustc Ty::ref_mutability.
func refMutability(t *ty.Ty) (ty.Mutability, bool) {
	if t.Kind() == ty.Ref {
		return t.Mutbl(), true
	}
	return 0, false
}

// project returns the value of projecting value (of type pt) by e (rustc
// VnState::project). e.ty is the field/cast type.
func (s *vnState) project(pt mirutil.PlaceTy, value vnIndex, e vnElem) (mirutil.PlaceTy, vnIndex, bool) {
	projTy := pt.ProjectionTy(s.tcx, e.placeElem(0))
	elem := e
	elem.ty = nil
	switch e.kind {
	case mir.ProjDeref:
		if m, ok := refMutability(pt.Ty); !ok || m != ty.Immut || !s.tcx.IsFreeze(s.env, projTy.Ty) {
			return projTy, noVn, false
		}
		if v := s.get(value); v.kind == vnAddress {
			if d := s.dereferenceAddress(v); d != noVn {
				return projTy, d, true
			}
		}
		// Derefs of the same nested reference may have different
		// lifetimes and cannot be unified (rust#155884, rust#130853).
		if s.tyMayHaveRef(projTy.Ty) {
			return projTy, noVn, false
		}
		// An immutable borrow points to the same value for its whole
		// lifetime.
		return projTy, s.insert(projTy.Ty, vnValue{vnKey: vnKey{kind: vnProjection, a: value, elem: elem}}), true
	case mir.ProjPhantomDeref:
		base.Bugf("mirxform: PhantomDeref in GVN")
	case mir.ProjField:
		v := s.get(value)
		switch v.kind {
		case vnAggregate:
			return projTy, v.list[e.index], true
		case vnUnion:
			if v.idx == e.index {
				return projTy, v.a, true
			}
		case vnProjection:
			// The read variant must be the written one: this pass does
			// not know which arm of a match it is in.
			if v.elem.kind == mir.ProjDowncast {
				if outer := s.get(v.a); outer.kind == vnAggregate && outer.idx == v.elem.index {
					return projTy, outer.list[e.index], true
				}
			}
		}
	case mir.ProjIndex:
		if v := s.get(value); v.kind == vnRepeat {
			return projTy, v.a, true
		}
	case mir.ProjConstantIndex:
		switch v := s.get(value); v.kind {
		case vnRepeat:
			return projTy, v.a, true
		case vnAggregate:
			off := e.offset
			if e.fromEnd {
				off = uint64(len(v.list)) - e.offset
			}
			if off >= uint64(len(v.list)) {
				return projTy, noVn, false
			}
			return projTy, v.list[off], true
		}
	}
	return projTy, s.insert(projTy.Ty, vnValue{vnKey: vnKey{kind: vnProjection, a: value, elem: elem}}), true
}

// simplifyPlaceProjection replaces the base of an indirect place and the
// Index locals of place by better locals or constant indices.
func (s *vnState) simplifyPlaceProjection(place *mir.Place, loc mir.Location) {
	// The pointer of an indirect place is a value: use another local
	// holding it.
	if place.IsIndirectFirstProjection() {
		if b := s.locals[place.Local]; b != noVn {
			if nl, ok := s.tryAsLocal(b, loc); ok && nl != place.Local {
				place.Local = nl
				s.reusedLocals.Insert(nl)
			}
		}
	}
	elems := place.Projection.Slice()
	var changed []mir.PlaceElem
	for i, e := range elems {
		if e.Kind != mir.ProjIndex {
			continue
		}
		idx := s.locals[e.Local]
		if idx == noVn {
			continue
		}
		if op, ok := s.evalToConst(idx); ok {
			if off, ok := s.ecx.ReadTargetUsize(op); ok && off != ^uint64(0) {
				if changed == nil {
					changed = slices.Clone(elems)
				}
				changed[i] = mir.ConstantIndexElem(off, off+1, false)
				continue
			}
		}
		if nl, ok := s.tryAsLocal(idx, loc); ok && nl != e.Local {
			if changed == nil {
				changed = slices.Clone(elems)
			}
			changed[i] = mir.IndexElem(nl)
			s.reusedLocals.Insert(nl)
		}
	}
	if changed != nil {
		place.Projection = mir.NewProjection(changed...)
	}
}

// computePlaceValue returns the value read from place, or a place ref
// holding the same value (rustc compute_place_value).
func (s *vnState) computePlaceValue(place mir.Place, loc mir.Location) (vnIndex, mir.PlaceRef) {
	elems := place.Projection.Slice()
	ref := mir.PlaceRef{Local: place.Local, Projection: elems}
	value := s.locals[place.Local]
	if value == noVn {
		return noVn, ref
	}
	pt := mirutil.PlaceTyFromTy(s.decls[place.Local].Ty)
	for i, e := range elems {
		// local and place[..i] hold the same value.
		if l, ok := s.tryAsLocal(value, loc); ok {
			ref = mir.PlaceRef{Local: l, Projection: elems[i:]}
		}
		vn := noVn
		if e.Kind == mir.ProjIndex {
			if vn = s.locals[e.Local]; vn == noVn {
				return noVn, ref
			}
		}
		var ok bool
		if pt, value, ok = s.project(pt, value, vnElemOf(e, vn, true)); !ok {
			return noVn, ref
		}
	}
	return value, ref
}

// simplifyPlaceValue returns the value read from place, pointing place to
// an existing place with the same value when there is one.
func (s *vnState) simplifyPlaceValue(place *mir.Place, loc mir.Location) vnIndex {
	s.simplifyPlaceProjection(place, loc)
	value, ref := s.computePlaceValue(*place, loc)
	if value != noVn {
		if np, ok := s.tryAsPlace(value, loc, true); ok && (np.Local != place.Local || np.Projection.Len() < place.Projection.Len()) {
			*place = np
			s.reusedLocals.Insert(np.Local)
		}
		return value
	}
	if ref.Local != place.Local || len(ref.Projection) < place.Projection.Len() {
		*place = ref.ToPlace()
		s.reusedLocals.Insert(ref.Local)
	}
	return noVn
}

func (s *vnState) simplifyOperand(op *mir.Operand, loc mir.Location) vnIndex {
	var value vnIndex
	switch op.Kind {
	case mir.OpRuntimeChecks:
		value = s.insert(ty.Types.Bool, vnValue{vnKey: vnKey{kind: vnRuntimeChecks, op: uint8(op.Checks)}})
	case mir.OpConstant:
		value = s.insertConstant(op.Const.Const)
	default:
		if value = s.simplifyPlaceValue(&op.Place, loc); value == noVn {
			return noVn
		}
	}
	if c, ok := s.tryAsConstant(value); ok {
		*op = mir.ConstantOf(c)
	} else if v := s.get(value); v.kind == vnRuntimeChecks {
		*op = mir.RuntimeChecksOf(mir.RuntimeChecks(v.op))
	}
	return value
}

func (s *vnState) simplifyRvalue(rvp *mir.Rvalue, loc mir.Location) vnIndex {
	var v vnValue
	switch rv := (*rvp).(type) {
	case *mir.Use:
		return s.simplifyOperand(&rv.Operand, loc)
	case *mir.Repeat:
		op := s.simplifyOperand(&rv.Operand, loc)
		if op == noVn {
			return noVn
		}
		v = vnValue{vnKey: vnKey{kind: vnRepeat, a: op, count: rv.Count}}
	case *mir.Aggregate:
		return s.simplifyAggregate(rvp, loc)
	case *mir.Ref:
		s.simplifyPlaceProjection(&rv.Place, loc)
		k := addrRefShared
		if rv.Kind == mir.BorrowMut {
			k = addrRefMut
		}
		return s.newPointer(rv.Place, k)
	case *mir.Reborrow:
		if rv.Mutability != ty.Mut {
			// CoerceShared is left alone for now.
			return noVn
		}
		op := mir.CopyOf(rv.Place)
		val := s.simplifyOperand(&op, loc)
		*rvp = &mir.Use{Operand: mir.CopyOf(rv.Place)}
		return val
	case *mir.RawPtr:
		s.simplifyPlaceProjection(&rv.Place, loc)
		k := addrRawConst
		switch rv.Kind {
		case mir.RawPtrMut:
			k = addrRawMut
		case mir.RawPtrFakeForPtrMetadata:
			k = addrRawFake
		}
		return s.newPointer(rv.Place, k)
	case *mir.WrapUnsafeBinder:
		op := s.simplifyOperand(&rv.Operand, loc)
		if op == noVn {
			return noVn
		}
		v = vnValue{vnKey: vnKey{kind: vnCast, cast: mir.SimpleCast(mir.CastTransmute), a: op}}
	case *mir.Cast:
		return s.simplifyCast(&rv.Kind, &rv.Operand, rv.Ty, loc)
	case *mir.BinaryOp:
		return s.simplifyBinary(rv.Op, &rv.Lhs, &rv.Rhs, loc)
	case *mir.UnaryOp:
		return s.simplifyUnary(rv.Op, &rv.Operand, loc)
	case *mir.Discriminant:
		p := s.simplifyPlaceValue(&rv.Place, loc)
		if p == noVn {
			return noVn
		}
		if d := s.simplifyDiscriminant(p); d != noVn {
			return d
		}
		v = vnValue{vnKey: vnKey{kind: vnDiscriminant, a: p}}
	case *mir.ThreadLocalRef:
		return noVn
	case *mir.CopyForDeref:
		base.Bugf("mirxform: CopyForDeref in runtime MIR")
	default:
		base.Bugf("mirxform: GVN: unexpected rvalue %T", rv)
	}
	return s.insert(mirutil.RvalueTy(s.tcx, s.decls, *rvp), v)
}

func (s *vnState) simplifyDiscriminant(place vnIndex) vnIndex {
	t := s.ty(place)
	v := s.get(place)
	if !t.IsEnum() || v.kind != vnAggregate {
		return noVn
	}
	d, ok := s.ecx.DiscriminantForVariant(t, mir.VariantIdx(v.idx))
	if !ok {
		return noVn
	}
	imm, ok := d.AsImmediate()
	if !ok || imm.Kind != consteval.ImmScalar {
		return noVn
	}
	return s.insertScalar(d.Layout().Ty, imm.A)
}

// tryAsPlaceElem converts a value projection back to a place projection
// whose Index local holds the index value at loc.
func (s *vnState) tryAsPlaceElem(t *ty.Ty, e vnElem, loc mir.Location) (mir.PlaceElem, bool) {
	l := mir.Local(0)
	if e.kind == mir.ProjIndex {
		var ok bool
		if l, ok = s.tryAsLocal(e.vn, loc); !ok {
			return mir.PlaceElem{}, false
		}
		s.reusedLocals.Insert(l)
	}
	pe := e.placeElem(l)
	switch e.kind {
	case mir.ProjField, mir.ProjOpaqueCast, mir.ProjUnwrapUnsafeBinder:
		pe.Ty = t
	}
	return pe, true
}

// simplifyAggregateToCopy returns the value an aggregate copies when its
// fields are the fields, in order, of one value of the same type.
func (s *vnState) simplifyAggregateToCopy(t *ty.Ty, variant mir.VariantIdx, fields []vnIndex) vnIndex {
	if len(fields) == 0 {
		return noVn
	}
	first := s.get(fields[0])
	if first.kind != vnProjection {
		return noVn
	}
	from := first.a
	for i, f := range fields {
		v := s.get(f)
		if v.kind != vnProjection || v.a != from || v.elem.kind != mir.ProjField || int(v.elem.index) != i {
			return noVn
		}
	}
	src := from
	if v := s.get(from); v.kind == vnProjection && v.elem.kind == mir.ProjDowncast {
		// Copying a variant needs no downcast; it must be the same one.
		if mir.VariantIdx(v.elem.index) != variant {
			return noVn
		}
		src = v.a
	}
	if s.ty(src) == t {
		return src
	}
	return noVn
}

func (s *vnState) simplifyAggregate(rvp *mir.Rvalue, loc mir.Location) vnIndex {
	tcx := s.tcx
	t := mirutil.RvalueTy(tcx, s.decls, *rvp)
	rv := (*rvp).(*mir.Aggregate)
	kind := rv.Kind
	if len(rv.Operands) == 0 {
		var isZst bool
		switch kind.Kind {
		case mir.AggArray, mir.AggTuple, mir.AggClosure, mir.AggCoroutineClosure:
			isZst = true
		case mir.AggAdt:
			// Only enums can be non-ZST.
			isZst = tcx.DefKind(kind.Def) != base.DefEnum
		case mir.AggCoroutine:
			// Coroutines hold at least their state.
		case mir.AggRawPtr:
			base.Bugf("mirxform: RawPtr aggregate without fields")
		}
		if isZst {
			return s.insertConstant(mir.ZeroSizedConst(t))
		}
	}
	fields := make([]vnIndex, len(rv.Operands))
	for i := range rv.Operands {
		op := &rv.Operands[i]
		if fields[i] = s.simplifyOperand(op, loc); fields[i] == noVn {
			fields[i] = s.newOpaque(mirutil.OperandTy(tcx, s.decls, op))
		}
	}
	var variant mir.VariantIdx
	switch kind.Kind {
	case mir.AggArray, mir.AggTuple:
		if len(fields) == 0 {
			base.Bugf("mirxform: empty aggregate after ZST check")
		}
	case mir.AggAdt:
		if kind.ActiveField != mir.NoField {
			// Unions are not tracked.
			if len(fields) == 0 {
				return noVn
			}
			return s.insert(t, vnValue{vnKey: vnKey{kind: vnUnion, idx: uint32(kind.ActiveField), a: fields[0]}})
		}
		variant = kind.Variant
	case mir.AggRawPtr:
		if len(fields) != 2 {
			base.Bugf("mirxform: RawPtr aggregate with %d fields", len(fields))
		}
		pointer, metadata := fields[0], fields[1]
		// Any thin pointer of matching mutability is fine as data.
		updated := false
		for {
			v := s.get(pointer)
			if v.kind != vnCast || v.cast.Kind != mir.CastPtrToPtr {
				break
			}
			from := s.ty(v.a)
			if from.Kind() != ty.RawPtr || t.Kind() != ty.RawPtr || from.Mutbl() != t.Mutbl() || !tcx.IsSized(s.env, from.Elem()) {
				break
			}
			pointer = v.a
			updated = true
		}
		if updated {
			if op, ok := s.tryAsOperand(pointer, loc); ok {
				rv.Operands[0] = op
			}
		}
		return s.insert(t, vnValue{vnKey: vnKey{kind: vnRawPtr, a: pointer, b: metadata}})
	}

	if t.IsArray() && len(fields) > 4 {
		first := fields[0]
		allEqual := true
		for _, f := range fields[1:] {
			if f != first {
				allEqual = false
				break
			}
		}
		if allEqual {
			n := ty.NewUsizeConst(uint64(len(fields)))
			if op, ok := s.tryAsOperand(first, loc); ok {
				*rvp = &mir.Repeat{Operand: op, Count: n}
			}
			return s.insert(t, vnValue{vnKey: vnKey{kind: vnRepeat, a: first, count: n}})
		}
	}
	if v := s.simplifyAggregateToCopy(t, variant, fields); v != noVn {
		if place, ok := s.tryAsPlace(v, loc, true); ok {
			s.reusedLocals.Insert(place.Local)
			*rvp = &mir.Use{Operand: mir.CopyOf(place)}
		}
		return v
	}
	return s.insert(t, vnValue{vnKey: vnKey{kind: vnAggregate, idx: uint32(variant)}, list: fields})
}

func isUnsizeCast(k mir.CastKind) bool {
	return k.Kind == mir.CastPointerCoercion && k.Coercion.Kind == ty.Unsize
}

// arrayLenOfPointee returns the length of the array a pointer type points
// to.
func arrayLenOfPointee(t *ty.Ty) (*ty.Const, bool) {
	p, ok := t.BuiltinDeref(true)
	if !ok || p.Kind() != ty.Array {
		return nil, false
	}
	return p.ArrayLen(), true
}

func pointsToSlice(t *ty.Ty) bool {
	p, ok := t.BuiltinDeref(true)
	return ok && p.Kind() == ty.Slice
}

func (s *vnState) simplifyUnary(op mir.UnOp, argOp *mir.Operand, loc mir.Location) vnIndex {
	arg := s.simplifyOperand(argOp, loc)
	if arg == noVn {
		return noVn
	}
	argTy := s.ty(arg)
	retTy := mirutil.UnOpTy(s.tcx, op, argTy)

	// PtrMetadata ignores *const/*mut/&/&mut: strip those distinctions.
	if op == mir.UnPtrMetadata {
		updated := false
	loop:
		for {
			v := s.get(arg)
			switch {
			case v.kind == vnCast && v.cast.Kind == mir.CastPtrToPtr && s.pointersHaveSameMetadata(s.ty(v.a), argTy):
				// Casts that keep the metadata.
				arg = v.a
			case v.kind == vnCast && isUnsizeCast(v.cast):
				// An unsizing cast sets the length of a wide pointer.
				n, ok := arrayLenOfPointee(s.ty(v.a))
				if !ok || !pointsToSlice(s.ty(arg)) {
					break loop
				}
				return s.insertConstant(mir.TyConstOf(ty.Types.Usize, n))
			case v.kind == vnAddress && v.addrDeref && len(v.proj) == 0:
				// `&mut *p` and `&raw *p` keep the metadata.
				arg = v.a
			default:
				break loop
			}
			updated = true
		}
		if updated {
			if o, ok := s.tryAsOperand(arg, loc); ok {
				*argOp = o
			}
		}
	}

	v := s.get(arg)
	var nv vnValue
	switch {
	case op == mir.UnNot && v.kind == vnUnaryOp && mir.UnOp(v.op) == mir.UnNot,
		op == mir.UnNeg && v.kind == vnUnaryOp && mir.UnOp(v.op) == mir.UnNeg:
		return v.a
	case op == mir.UnNot && v.kind == vnBinaryOp && mir.BinOp(v.op) == mir.BinEq:
		nv = vnValue{vnKey: vnKey{kind: vnBinaryOp, op: uint8(mir.BinNe), a: v.a, b: v.b}}
	case op == mir.UnNot && v.kind == vnBinaryOp && mir.BinOp(v.op) == mir.BinNe:
		nv = vnValue{vnKey: vnKey{kind: vnBinaryOp, op: uint8(mir.BinEq), a: v.a, b: v.b}}
	case op == mir.UnPtrMetadata && v.kind == vnRawPtr:
		return v.b
	default:
		if op == mir.UnPtrMetadata && v.kind == vnCast && isUnsizeCast(v.cast) {
			if pointsToSlice(argTy) {
				if n, ok := arrayLenOfPointee(s.ty(v.a)); ok {
					return s.insertConstant(mir.TyConstOf(ty.Types.Usize, n))
				}
			}
		}
		nv = vnValue{vnKey: vnKey{kind: vnUnaryOp, op: uint8(op), a: arg}}
	}
	return s.insert(retTy, nv)
}

func (s *vnState) simplifyBinary(op mir.BinOp, lhsOp, rhsOp *mir.Operand, loc mir.Location) vnIndex {
	lhs := s.simplifyOperand(lhsOp, loc)
	rhs := s.simplifyOperand(rhsOp, loc)
	if canonicalizeBinaryOperands(s.tcx, s.decls, op, lhsOp, rhsOp) {
		lhs, rhs = rhs, lhs
	}
	// Short-circuit only after both operands were simplified.
	if lhs == noVn || rhs == noVn {
		return noVn
	}
	lhsTy := s.ty(lhs)

	// Comparing pointers: drop PtrToPtr casts if both come from the same
	// type and keep the metadata.
	if op.IsComparison() && lhsTy.IsAnyPtr() {
		lv, rv := s.get(lhs), s.get(rhs)
		if lv.kind == vnCast && lv.cast.Kind == mir.CastPtrToPtr && rv.kind == vnCast && rv.cast.Kind == mir.CastPtrToPtr {
			if from := s.ty(lv.a); from == s.ty(rv.a) && s.pointersHaveSameMetadata(from, lhsTy) {
				lhs, rhs = lv.a, rv.a
				if lo, ok := s.tryAsOperand(lhs, loc); ok {
					if ro, ok := s.tryAsOperand(rhs, loc); ok {
						*lhsOp, *rhsOp = lo, ro
					}
				}
			}
		}
	}
	if v := s.simplifyBinaryInner(op, lhsTy, lhs, rhs); v != noVn {
		return v
	}
	t := mirutil.BinOpTy(s.tcx, op, lhsTy, s.ty(rhs))
	return s.insert(t, vnValue{vnKey: vnKey{kind: vnBinaryOp, op: uint8(op), a: lhs, b: rhs}})
}

// bitsOrValue is rustc's Either<u128, VnIndex> of simplify_binary_inner.
type bitsOrValue struct {
	isBits bool
	bits   base.Uint128
	vn     vnIndex
}

func (s *vnState) simplifyBinaryInner(op mir.BinOp, lhsTy *ty.Ty, lhs, rhs vnIndex) vnIndex {
	// Floats are too weird for the rules below.
	if !lhsTy.IsIntegral() && !lhsTy.IsBool() && !lhsTy.IsChar() && !lhsTy.IsAnyPtr() {
		return noVn
	}
	l, ok := s.ecx.LayoutOf(lhsTy)
	if !ok {
		return noVn
	}
	asBits := func(v vnIndex) bitsOrValue {
		c, ok := s.evalToConst(v)
		if ok && l.BackendRepr.IsScalar() {
			// A wide pointer is not evaluated to bits.
			if sc, ok := s.ecx.ReadScalar(c); ok {
				if b, ok := sc.TryToBits(uint64(c.Layout().Size)); ok {
					return bitsOrValue{isBits: true, bits: b}
				}
			}
		}
		return bitsOrValue{vn: v}
	}
	a, b := asBits(lhs), asBits(rhs)
	isBits := func(x bitsOrValue, v uint64) bool { return x.isBits && x.bits == base.U128From64(v) }
	ones := l.Size.Truncate(base.Uint128{Hi: ^uint64(0), Lo: ^uint64(0)})
	isOnes := func(x bitsOrValue) bool {
		return x.isBits && (x.bits == ones || (lhsTy.IsBool() && x.bits == base.U128From64(1)))
	}
	zero := func() vnIndex { return s.insertScalar(lhsTy, mir.ScalarFromUint(base.Uint128{}, uint8(l.Size))) }

	result := noVn
	switch {
	// Neutral elements.
	case (op == mir.BinAdd || op == mir.BinAddWithOverflow || op == mir.BinAddUnchecked || op == mir.BinBitOr || op == mir.BinBitXor) &&
		isBits(a, 0) && !b.isBits:
		result = b.vn
	case (op == mir.BinAdd || op == mir.BinAddWithOverflow || op == mir.BinAddUnchecked || op == mir.BinBitOr || op == mir.BinBitXor ||
		op == mir.BinSub || op == mir.BinSubWithOverflow || op == mir.BinSubUnchecked || op == mir.BinOffset || op == mir.BinShl || op == mir.BinShr) &&
		!a.isBits && isBits(b, 0):
		result = a.vn
	case (op == mir.BinMul || op == mir.BinMulWithOverflow || op == mir.BinMulUnchecked) && isBits(a, 1) && !b.isBits:
		result = b.vn
	case (op == mir.BinMul || op == mir.BinMulWithOverflow || op == mir.BinMulUnchecked || op == mir.BinDiv) && !a.isBits && isBits(b, 1):
		result = a.vn
	// `x & ALL_ONES` is x.
	case op == mir.BinBitAnd && !a.isBits && isOnes(b):
		result = a.vn
	case op == mir.BinBitAnd && isOnes(a) && !b.isBits:
		result = b.vn
	// Absorbing elements.
	case (op == mir.BinMul || op == mir.BinMulWithOverflow || op == mir.BinMulUnchecked || op == mir.BinBitAnd) && isBits(b, 0),
		op == mir.BinRem && isBits(b, 1),
		(op == mir.BinMul || op == mir.BinMulWithOverflow || op == mir.BinMulUnchecked || op == mir.BinDiv || op == mir.BinRem ||
			op == mir.BinBitAnd || op == mir.BinShl || op == mir.BinShr) && isBits(a, 0):
		result = zero()
	// `x | ALL_ONES` is ALL_ONES.
	case op == mir.BinBitOr && isOnes(b):
		result = s.insertScalar(lhsTy, mir.ScalarFromUint(b.bits, uint8(l.Size)))
	case op == mir.BinBitOr && isOnes(a):
		result = s.insertScalar(lhsTy, mir.ScalarFromUint(a.bits, uint8(l.Size)))
	// Sub/Xor with itself.
	case (op == mir.BinSub || op == mir.BinSubWithOverflow || op == mir.BinSubUnchecked || op == mir.BinBitXor) && a == b:
		result = zero()
	// Comparisons: bits are compared; proven-equal values are equal;
	// inequality is not proven.
	case op == mir.BinEq && a.isBits && b.isBits:
		result = s.insertBool(a.bits == b.bits)
	case op == mir.BinEq && a == b:
		result = s.insertBool(true)
	case op == mir.BinNe && a.isBits && b.isBits:
		result = s.insertBool(a.bits != b.bits)
	case op == mir.BinNe && a == b:
		result = s.insertBool(false)
	default:
		return noVn
	}
	if op.IsOverflowing() {
		t := ty.NewTup(s.ty(result), ty.Types.Bool)
		f := s.insertBool(false)
		return s.insertTuple(t, []vnIndex{result, f})
	}
	return result
}

func (s *vnState) simplifyCast(kindp *mir.CastKind, opp *mir.Operand, to *ty.Ty, loc mir.Location) vnIndex {
	kind := *kindp
	value := s.simplifyOperand(opp, loc)
	if value == noVn {
		return noVn
	}
	from := s.ty(value)
	if from == to {
		return value
	}
	if kind.Kind == mir.CastPointerCoercion && (kind.Coercion.Kind == ty.ReifyFnPointer || kind.Coercion.Kind == ty.ClosureFnPointer) {
		// Each reification of a generic fn may give another pointer.
		return s.newOpaque(to)
	}
	everUpdated := false
	for {
		updated := false
		// Transmutes between raw pointers with the same metadata are
		// pointer casts.
		if kind.Kind == mir.CastTransmute && from.Kind() == ty.RawPtr && to.Kind() == ty.RawPtr && s.pointersHaveSameMetadata(from, to) {
			kind = mir.SimpleCast(mir.CastPtrToPtr)
			updated = true
		}
		// Casting away the metadata of from_raw_parts gives its thin
		// pointer.
		if kind.Kind == mir.CastPtrToPtr {
			if v := s.get(value); v.kind == vnRawPtr && to.Kind() == ty.RawPtr && s.tcx.IsSized(s.env, to.Elem()) {
				from = s.ty(v.a)
				value = v.a
				updated = true
				if from == to {
					return value
				}
			}
		}
		// An aggregate whose bytes all come from one field transmutes as
		// that field.
		if kind.Kind == mir.CastTransmute {
			if v := s.get(value); v.kind == vnAggregate {
				if fi, ft, ok := s.valueIsAllInOneField(from, mir.VariantIdx(v.idx)); ok {
					from = ft
					value = v.list[fi]
					updated = true
					if ft == to {
						return value
					}
				}
			}
		}
		// Cast-then-cast.
		if v := s.get(value); v.kind == vnCast {
			inner, innerFrom := v.cast.Kind, s.ty(v.a)
			var nk mir.CastKindTag
			ok := false
			switch {
			case inner == mir.CastPtrToPtr && kind.Kind == mir.CastPtrToPtr:
				// Narrowing in the middle is fine for pointer casts.
				nk, ok = mir.CastPtrToPtr, true
			case inner == mir.CastPtrToPtr && kind.Kind == mir.CastTransmute && s.pointersHaveSameMetadata(innerFrom, from):
				nk, ok = mir.CastTransmute, true
			case inner == mir.CastTransmute && kind.Kind == mir.CastPtrToPtr && s.pointersHaveSameMetadata(from, to):
				nk, ok = mir.CastTransmute, true
			case inner == mir.CastTransmute && kind.Kind == mir.CastTransmute && !s.transmuteMayHaveNicheOfInterestToBackend(innerFrom, from, to):
				nk, ok = mir.CastTransmute, true
			}
			if ok {
				kind = mir.SimpleCast(nk)
				from = innerFrom
				value = v.a
				updated = true
				if innerFrom == to {
					return value
				}
			}
		}
		if !updated {
			break
		}
		everUpdated = true
	}
	if everUpdated {
		if op, ok := s.tryAsOperand(value, loc); ok {
			*opp = op
			*kindp = kind
		}
	}
	return s.insert(to, vnValue{vnKey: vnKey{kind: vnCast, cast: kind, a: value}})
}

// pointersHaveSameMetadata reports whether two pointer types have the
// same metadata type, normalized if needed.
func (s *vnState) pointersHaveSameMetadata(l, r *ty.Ty) bool {
	lm := s.tcx.PointeeMetadataTyOrProjection(l)
	rm := s.tcx.PointeeMetadataTyOrProjection(r)
	if lm == rm {
		return true
	}
	ln, ok1 := s.tcx.TryNormalizeErasingRegions(s.env, lm)
	rn, ok2 := s.tcx.TryNormalizeErasingRegions(s.env, rm)
	return ok1 && ok2 && ln == rn
}

// gvnRecursionLimit is rustc's default recursion limit, used by
// tyMayHaveRef.
const gvnRecursionLimit = 128

// tyMayHaveRef reports whether values of t may contain references.
func (s *vnState) tyMayHaveRef(t *ty.Ty) bool { return s.tyMayHaveRefDepth(t, 0) }

func (s *vnState) tyMayHaveRefDepth(t *ty.Ty, depth int) bool {
	if depth > gvnRecursionLimit {
		return true
	}
	depth++
	switch t.Kind() {
	case ty.Int, ty.Uint, ty.Float, ty.Bool, ty.Char, ty.Str, ty.Never, ty.FnDef, ty.Error, ty.FnPtr:
		return false
	case ty.Tuple:
		for _, f := range t.TupleFields().Slice() {
			if s.tyMayHaveRefDepth(f, depth) {
				return true
			}
		}
		return false
	case ty.Slice, ty.Array, ty.Pat:
		return s.tyMayHaveRefDepth(t.Elem(), depth)
	case ty.Adt:
		args := t.Args()
		for _, f := range t.AdtDef().AllFields() {
			if s.tyMayHaveRefDepth(s.tcx.TypeOfInstantiated(f.Did, args), depth) {
				return true
			}
		}
		return false
	}
	return true
}

// transmuteMayHaveNicheOfInterestToBackend reports whether a transmute
// through middle may tell the backend something (its niche) that from and
// to do not.
func (s *vnState) transmuteMayHaveNicheOfInterestToBackend(from, middle, to *ty.Ty) bool {
	ml, ok := s.ecx.LayoutOf(middle)
	if !ok || ml.Uninhabited {
		return true
	}
	switch ml.BackendRepr.Kind {
	case layout.ReprScalar:
		mid := ml.BackendRepr.A
		if mid.IsAlwaysValid() {
			return false
		}
		if fl, ok := s.ecx.LayoutOf(from); ok && !fl.Uninhabited && fl.Size == ml.Size && fl.BackendRepr.Kind == layout.ReprScalar &&
			mid.Range().ContainsRange(fl.BackendRepr.A.Range(), ml.Size) {
			return false
		}
		if tl, ok := s.ecx.LayoutOf(to); ok && !tl.Uninhabited && tl.Size == ml.Size && tl.BackendRepr.Kind == layout.ReprScalar &&
			mid.Range().ContainsRange(tl.BackendRepr.A.Range(), ml.Size) {
			return false
		}
		return true
	case layout.ReprScalarPair:
		return !ml.BackendRepr.A.IsAlwaysValid() || !ml.BackendRepr.B.IsAlwaysValid()
	}
	return false
}

// valueIsAllInOneField returns the field holding all the bytes of values
// of variant of t.
func (s *vnState) valueIsAllInOneField(t *ty.Ty, variant mir.VariantIdx) (int, *ty.Ty, bool) {
	if l, ok := s.ecx.LayoutOf(t); ok && l.Variants.Kind == layout.VariantsSingle && l.Variants.Index == int(variant) {
		if fi, fl, ok := l.NonOneZSTField(middle.LayoutCx{Tcx: s.tcx, Env: s.env}); ok && l.Size == fl.Size {
			// The variant check avoids reading the tag of an enum with
			// no fields in any variant.
			return fi, fl.Ty, true
		}
	}
	if t.Kind() == ty.Adt {
		adt := t.AdtDef()
		if adt.IsStruct() && adt.Repr.Transparent() {
			if fs := adt.NonEnumVariant().Fields; len(fs) == 1 {
				return 0, s.tcx.TypeOfInstantiated(fs[0].Did, t.Args()), true
			}
		}
	}
	return 0, nil, false
}

// tryAsOperand returns a constant or a place holding index at loc.
func (s *vnState) tryAsOperand(index vnIndex, loc mir.Location) (mir.Operand, bool) {
	if c, ok := s.tryAsConstant(index); ok {
		return mir.ConstantOf(c), true
	}
	if v := s.get(index); v.kind == vnRuntimeChecks {
		return mir.RuntimeChecksOf(mir.RuntimeChecks(v.op)), true
	}
	if p, ok := s.tryAsPlace(index, loc, false); ok {
		s.reusedLocals.Insert(p.Local)
		return mir.CopyOf(p), true
	}
	return mir.Operand{}, false
}

// tryAsConstant returns the constant to write in MIR for index: an
// already evaluated constant as is, else its evaluation, else the
// deterministic unevaluated constant.
func (s *vnState) tryAsConstant(index vnIndex) (*mir.ConstOperand, bool) {
	v := s.get(index)
	if v.kind == vnConstant && !isUniqueConstant(v) && v.konst.Kind == mir.ConstVal {
		return &mir.ConstOperand{Const: v.konst}, true
	}
	if c, ok := s.tryAsEvaluatedConstant(index); ok {
		return &mir.ConstOperand{Const: c}, true
	}
	if v.kind == vnConstant && !isUniqueConstant(v) {
		return &mir.ConstOperand{Const: v.konst}, true
	}
	return nil, false
}

// tryAsPlace returns a place holding index whose locals strictly dominate
// loc (rustc try_as_place); the caller records the base local as reused.
func (s *vnState) tryAsPlace(index vnIndex, loc mir.Location, allowComplex bool) (mir.Place, bool) {
	var proj []mir.PlaceElem
	for {
		if l, ok := s.tryAsLocal(index, loc); ok {
			for i, j := 0, len(proj)-1; i < j; i, j = i+1, j-1 {
				proj[i], proj[j] = proj[j], proj[i]
			}
			return mir.NewPlace(l, proj...), true
		}
		if n := len(proj); n > 0 && proj[n-1].Kind == mir.ProjDeref {
			// Deref is only allowed first.
			return mir.Place{}, false
		}
		v := s.get(index)
		if v.kind != vnProjection || !(allowComplex || v.elem.isStableOffset()) {
			return mir.Place{}, false
		}
		pe, ok := s.tryAsPlaceElem(s.ty(index), v.elem, loc)
		if !ok {
			return mir.Place{}, false
		}
		if pe.Kind == mir.ProjDeref {
			// A new deref is fine only of an immutable argument, whose
			// pointee cannot change in the body.
			p := s.get(v.a)
			if m, ok := refMutability(s.ty(v.a)); p.kind != vnArgument || !ok || m != ty.Immut {
				return mir.Place{}, false
			}
		}
		proj = append(proj, pe)
		index = v.a
	}
}

// tryAsLocal returns an SSA local holding index whose assignment
// dominates loc.
func (s *vnState) tryAsLocal(index vnIndex, loc mir.Location) (mir.Local, bool) {
	for _, l := range s.revLocals[index] {
		if s.ssa.assignmentDominates(s.doms, l, loc) {
			return l, true
		}
	}
	return 0, false
}

func (s *vnState) VisitPlace(place *mir.Place, ctx mir.PlaceContext, loc mir.Location) {
	s.simplifyPlaceProjection(place, loc)
	mir.SuperPlaceMut(s, place, ctx, loc)
}

func (s *vnState) VisitOperand(op *mir.Operand, loc mir.Location) {
	s.simplifyOperand(op, loc)
	mir.SuperOperandMut(s, op, loc)
}

func (s *vnState) VisitAssign(lhs *mir.Place, rvp *mir.Rvalue, loc mir.Location) {
	s.simplifyPlaceProjection(lhs, loc)
	value := s.simplifyRvalue(rvp, loc)
	if value != noVn {
		if c, ok := s.tryAsConstant(value); ok {
			*rvp = &mir.Use{Operand: mir.ConstantOf(c)}
		} else if p, ok := s.tryAsPlace(value, loc, false); ok {
			if u, isUse := (*rvp).(*mir.Use); !isUse || !u.Operand.IsPlace() || u.Operand.Place != p {
				*rvp = &mir.Use{Operand: mir.CopyOf(p)}
				s.reusedLocals.Insert(p.Local)
			}
		}
	}
	if l, ok := lhs.AsLocal(); ok && s.ssa.isSsa(l) {
		// The rvalue may be a subtype of the local (rust#112651): only
		// exact types are reusable.
		if rt := mirutil.RvalueTy(s.tcx, s.decls, *rvp); s.decls[l].Ty == rt {
			if value == noVn {
				value = s.newOpaque(rt)
			}
			s.assign(l, value)
		}
	}
}

func (s *vnState) VisitTerminator(t *mir.Terminator, loc mir.Location) {
	if call, ok := t.Kind.(*mir.Call); ok {
		if l, ok := call.Destination.AsLocal(); ok && s.ssa.isSsa(l) {
			s.assign(l, s.newOpaque(s.decls[l].Ty))
		}
	}
	mir.SuperTerminatorMut(s, t, loc)
}

// gvnStorageRemover turns moves of reused locals into copies and removes
// the storage markers of storageToRemove (rustc StorageRemover).
type gvnStorageRemover struct {
	mir.MutVisitorBase
	reused          *dataflow.DenseBitSet[mir.Local]
	storageToRemove *dataflow.DenseBitSet[mir.Local]
}

func (r *gvnStorageRemover) VisitOperand(op *mir.Operand, _ mir.Location) {
	if op.Kind == mir.OpMove && !op.Place.IsIndirectFirstProjection() && r.reused.Contains(op.Place.Local) {
		op.Kind = mir.OpCopy
	}
}

func (r *gvnStorageRemover) VisitStatement(st *mir.Statement, loc mir.Location) {
	if (st.Kind == mir.StmtStorageLive || st.Kind == mir.StmtStorageDead) && r.storageToRemove.Contains(st.Local) {
		// Both markers of a local must go (#107511).
		st.MakeNop()
		return
	}
	mir.SuperStatementMut(r, st, loc)
}

// gvnStorageChecker marks the reused locals that may be uninitialized at
// a use for storage marker removal (rustc gvn::StorageChecker).
type gvnStorageChecker struct {
	mir.VisitorBase
	reused          *dataflow.DenseBitSet[mir.Local]
	storageToRemove *dataflow.DenseBitSet[mir.Local]
	maybeUninit     *dataflow.ResultsCursor[*dataflow.DenseBitSet[mir.Local]]
}

func (c *gvnStorageChecker) VisitLocal(l mir.Local, ctx mir.PlaceContext, loc mir.Location) {
	switch ctx {
	case mir.CtxAsmOutput, mir.CtxCall, mir.CtxStore, mir.CtxYield, mir.CtxStorageLive, mir.CtxStorageDead, mir.CtxVarDebugInfo:
		// These do not need the local initialized, and GVN does not
		// move mutations.
		return
	}
	if !c.reused.Contains(l) || c.storageToRemove.Contains(l) {
		return
	}
	c.maybeUninit.SeekBeforePrimaryEffect(loc)
	if c.maybeUninit.Get().Contains(l) {
		c.storageToRemove.Insert(l)
	}
}
