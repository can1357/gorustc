package consteval

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// Operands (rustc interpret/operand.rs): evaluating MIR operands and
// constants, and reading immediates out of operands.

// evalOperand evaluates op in the current frame.
func (ecx *interp) evalOperand(op *mir.Operand) opTy {
	switch op.Kind {
	case mir.OpCopy, mir.OpMove:
		return ecx.evalPlaceToOp(op.Place)
	case mir.OpConstant:
		return ecx.evalConstOperand(op.Const)
	}
	// The CTFE machine treats every runtime check as enabled (rustc
	// CompileTimeMachine::runtime_checks).
	return scalarOp(mir.ScalarFromBool(true), ecx.boolLayout())
}

// evalConstOperand evaluates a constant of the current frame, caching the
// result per frame body.
func (ecx *interp) evalConstOperand(c *mir.ConstOperand) opTy {
	bi := ecx.frame().info
	if op, ok := bi.consts[c]; ok {
		return op
	}
	op := ecx.evalMirConst(bi, c.Const, c.Span)
	if bi.consts == nil {
		bi.consts = make(map[*mir.ConstOperand]opTy)
	}
	bi.consts[c] = op
	return op
}

// evalMirConst evaluates a MIR constant of body bi (rustc eval_mir_constant).
func (ecx *interp) evalMirConst(bi *bodyInfo, c mir.Const, span base.Span) opTy {
	if bi == nil {
		// No frame (rustc eval_mir_constant called by a MIR optimization):
		// the constant is evaluated as it is; generic ones are too generic.
		if c.Kind != mir.ConstVal && constFlags(c)&monoFlags != 0 {
			ecx.throwTooGeneric()
		}
	} else if constFlags(c)&monoFlags != 0 {
		if bi.inst.Def.HasPolymorphicMirBody() && constFlags(c)&ty.HasParam != 0 {
			c.Ty = ty.Instantiate(c.Ty, bi.inst.Args)
			switch c.Kind {
			case mir.ConstTy:
				c.TyConst = ty.Instantiate(c.TyConst, bi.inst.Args)
			case mir.ConstUnevaluated:
				c.Uneval.Args = ty.Instantiate(c.Uneval.Args, bi.inst.Args)
			}
		}
		if constFlags(c)&ty.HasParam != 0 {
			ecx.throwTooGeneric()
		}
		c = mirutil.MonomorphizeMirConst(ecx.tcx, bi.inst, ecx.env, c)
	}
	switch c.Kind {
	case mir.ConstVal:
		return ecx.constValToOp(c.Val, c.Ty)
	case mir.ConstUnevaluated:
		v, err := ecx.tcx.ConstEvalResolve(ecx.env, c.Uneval, span)
		if err != nil {
			ecx.throwHandled(err)
		}
		return ecx.constValToOp(v, c.Ty)
	}
	tc := c.TyConst
	switch tc.Kind() {
	case ty.ConstValue:
		return ecx.constValToOp(ecx.tcx.ValTreeToConstVal(tc), tc.Ty())
	case ty.ConstError:
		ecx.throwf("erroneous constant encountered")
	case ty.ConstUnevaluated:
		uv := tc.Unevaluated()
		vt, bad, err := ecx.tcx.ConstEvalResolveForTypeck(ecx.env, uv, span)
		if err != nil {
			ecx.throwHandled(err)
		}
		if bad != nil {
			ecx.throwf("constant of type `%s` has no value tree", ecx.tcx.TyString(bad))
		}
		return ecx.constValToOp(ecx.tcx.ValTreeToConstVal(ty.NewValueConst(c.Ty, vt)), c.Ty)
	}
	ecx.throwTooGeneric()
	return opTy{}
}

// constFlags returns the type flags of everything c mentions.
func constFlags(c mir.Const) ty.TypeFlags {
	f := c.Ty.Flags()
	switch c.Kind {
	case mir.ConstTy:
		f |= c.TyConst.Flags()
	case mir.ConstUnevaluated:
		f |= c.Uneval.Args.Flags()
	}
	return f
}

// constValToOp turns an evaluated constant into an operand (rustc
// const_val_to_op).
func (ecx *interp) constValToOp(v mir.ConstValue, t *ty.Ty) opTy {
	l := ecx.layoutOf(t)
	switch v.Kind {
	case mir.ConstValScalar:
		return scalarOp(v.Scalar, l)
	case mir.ConstValZeroSized:
		return immOp(immediate{}, l)
	case mir.ConstValSlice:
		// Constant data: no mutation allowed.
		p := mir.Pointer{Prov: mir.ProvenanceOf(v.AllocId).AsImmutable()}
		return immOp(immFromPair(ptrScalar(p), scalarFromUsize(v.Meta)), l)
	}
	return memOp(mplace{ptr: mir.Pointer{Prov: mir.ProvenanceOf(v.AllocId).AsImmutable(), Offset: v.Offset}}, l)
}

// localToOp returns the value of local l of frame fi (rustc local_to_op).
func (ecx *interp) localToOp(fi int, l mir.Local) opTy {
	ls := ecx.local(fi, l)
	if !ls.live {
		ecx.throwf("accessing a dead local variable")
	}
	lay := ecx.localLayout(fi, l)
	if ls.inMem {
		return memOp(ls.mp, lay)
	}
	return immOp(ls.imm, lay)
}

// evalPlaceToOp reads place p of the current frame as an operand without
// forcing locals into memory (rustc eval_place_to_op).
func (ecx *interp) evalPlaceToOp(p mir.Place) opTy {
	fi := len(ecx.stack) - 1
	op := ecx.localToOp(fi, p.Local)
	for _, e := range p.Projection.Slice() {
		op = ecx.projectOp(op, e)
	}
	return op
}

// placeToOp reads a place as an operand.
func (ecx *interp) placeToOp(pl placeTy) opTy {
	if pl.isLocal {
		op := ecx.localToOp(pl.frame, pl.local)
		op.lay = pl.lay
		return op
	}
	return memOp(pl.mp, pl.lay)
}

// readImmediate returns the immediate value of op, loading it from memory
// if needed; op's layout must allow immediates (rustc read_immediate).
func (ecx *interp) readImmediate(op opTy) immediate {
	if op.isImm {
		return op.imm
	}
	if !isImmLayout(op.lay) {
		base.Bugf("consteval: read_immediate of %v", op.lay)
	}
	return ecx.readImmFromMem(op.mp, op.lay)
}

// readImmFromMem loads a value of immediate layout l from memory (rustc
// read_immediate_from_mplace_raw).
func (ecx *interp) readImmFromMem(mp mplace, l layout.TyAndLayout) immediate {
	if l.Size == 0 {
		return immediate{}
	}
	r := l.BackendRepr
	switch r.Kind {
	case layout.ReprScalar:
		size := uint64(r.A.Size())
		a, off := ecx.ptrAlloc(mp.ptr, size, false)
		return immFromScalar(ecx.readScalar(a, off, size, r.A.Value.Kind == layout.PrimPointer))
	case layout.ReprScalarPair:
		a, off := ecx.ptrAlloc(mp.ptr, uint64(l.Size), false)
		as, bs := uint64(r.A.Size()), uint64(r.B.Size())
		va := ecx.readScalar(a, off, as, r.A.Value.Kind == layout.PrimPointer)
		vb := ecx.readScalar(a, off+uint64(r.BOffset), bs, r.B.Value.Kind == layout.PrimPointer)
		return immFromPair(va, vb)
	}
	base.Bugf("consteval: reading %v as an immediate", l)
	return immediate{}
}

// readScalar returns the scalar of an operand of Scalar layout.
func (ecx *interp) readScalarOp(op opTy) mir.Scalar {
	imm := ecx.readImmediate(op)
	if imm.kind != immScalar {
		if imm.kind == immUninit {
			ecx.throwf("using uninitialized data, but this operation requires initialized memory")
		}
		base.Bugf("consteval: read_scalar of a scalar pair (%v)", op.lay.Ty)
	}
	return imm.a
}

// scalarInt returns the integer of a scalar, failing for pointers.
func (ecx *interp) scalarInt(s mir.Scalar) ty.ScalarInt {
	if s.IsPtr {
		ecx.throwf("unable to turn pointer into integer")
	}
	return s.Int
}

func (ecx *interp) readIntOp(op opTy) ty.ScalarInt { return ecx.scalarInt(ecx.readScalarOp(op)) }

// readUsize reads a usize operand.
func (ecx *interp) readUsize(op opTy) uint64 {
	s := ecx.readIntOp(op)
	if s.Size() != mir.PointerSize {
		base.Bugf("consteval: reading %d-byte integer as usize", s.Size())
	}
	return s.Data().Lo
}

// readBool reads a bool operand.
func (ecx *interp) readBool(op opTy) bool {
	s := ecx.readIntOp(op)
	switch {
	case s.Size() == 1 && s.Data().Lo == 0 && s.Data().Hi == 0:
		return false
	case s.Size() == 1 && s.Data().Lo == 1 && s.Data().Hi == 0:
		return true
	}
	ecx.throwf("interpreting an invalid 8-bit value as a bool: 0x%02x", s.Data().Lo)
	return false
}

// readPointer reads the (data) pointer of a thin or wide pointer operand.
func (ecx *interp) readPointer(op opTy) mir.Pointer {
	imm := ecx.readImmediate(op)
	if imm.kind == immUninit {
		ecx.throwf("using uninitialized data, but this operation requires initialized memory")
	}
	return imm.a.ToPointer()
}

// toBool returns the value of a bool scalar.
func (ecx *interp) toBool(s mir.Scalar) bool {
	b, ok := s.TryToBool()
	if !ok {
		ecx.throwf("interpreting an invalid value as a bool")
	}
	return b
}

// readStr reads the bytes of a str place.
func (ecx *interp) readStr(mp mplace) string {
	if !mp.hasMeta {
		base.Bugf("consteval: read_str of a thin place")
	}
	n := ecx.scalarInt(mp.meta).Data().Lo
	return string(ecx.readBytes(mp.ptr, n))
}
