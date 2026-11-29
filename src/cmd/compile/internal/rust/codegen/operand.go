package codegen

import (
	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// This file is a port of rustc_codegen_ssa/src/mir/operand.rs plus the
// load/store parts of the LLVM builder.

// loadScalar loads a scalar of layout s from ptr+off.
func (fx *fnCx) loadScalar(s layout.Scalar, ptr backend.Value, off int64) val {
	t, wide := scalarType(s, fx.span)
	if wide {
		return val{fx.fb.Load(backend.I64, ptr, off), fx.fb.Load(backend.I64, ptr, off+8)}
	}
	return single(fx.fb.Load(t, ptr, off))
}

// storeScalar stores v at ptr+off.
func (fx *fnCx) storeScalar(v val, ptr backend.Value, off int64) {
	fx.fb.Store(v.lo, ptr, off)
	if v.wide() {
		fx.fb.Store(v.hi, ptr, off+8)
	}
}

// loadOperand reads the value of a place (rustc load_operand).
func (fx *fnCx) loadOperand(p placeRef) operandRef {
	l := p.layout
	if l.IsZST() {
		return zstOperand(l)
	}
	switch l.BackendRepr.Kind {
	case layout.ReprScalar:
		return immOperand(fx.loadScalar(l.BackendRepr.A, p.ptr, 0), l)
	case layout.ReprScalarPair:
		a := fx.loadScalar(l.BackendRepr.A, p.ptr, 0)
		b := fx.loadScalar(l.BackendRepr.B, p.ptr, int64(l.BackendRepr.BOffset))
		return pairOperand(a, b, l)
	}
	return operandRef{kind: opRef, ref: p.placeValue, layout: l}
}

// storeOperand writes op to dest (rustc OperandValue::store).
func (fx *fnCx) storeOperand(op operandRef, dest placeRef) {
	switch op.kind {
	case opZST:
	case opImm:
		fx.storeScalar(op.a, dest.ptr, 0)
	case opPair:
		r := dest.layout.BackendRepr
		if r.Kind != layout.ReprScalarPair {
			r = op.layout.BackendRepr
		}
		fx.storeScalar(op.a, dest.ptr, 0)
		fx.storeScalar(op.b, dest.ptr, int64(r.BOffset))
	case opRef:
		if op.layout.IsUnsized() {
			size, _ := fx.sizeAndAlignOfDst(op.layout.Ty, op.ref.meta)
			fx.fb.MemcpyDyn(dest.ptr, op.ref.ptr, size)
			return
		}
		if op.ref.ptr != dest.ptr && op.layout.Size != 0 {
			fx.fb.Memcpy(dest.ptr, op.ref.ptr, int64(op.layout.Size))
		}
	}
}

// spill stores op in a new stack slot and returns the slot.
func (fx *fnCx) spill(op operandRef) placeRef {
	if op.kind == opRef {
		return placeRef{op.ref, op.layout}
	}
	p := fx.newSlot(op.layout)
	fx.storeOperand(op, p)
	return p
}

// retype reinterprets op with layout l (same backend representation).
func retype(op operandRef, l layout.TyAndLayout) operandRef {
	op.layout = l
	return op
}

// extractField returns field i of an immediate or pair operand (rustc
// OperandRef::extract_field); unusual shapes go through memory.
func (fx *fnCx) extractField(op operandRef, i int) operandRef {
	fl := fx.lcx.FieldOf(op.layout, i)
	off := op.layout.Fields.Offset(i)
	switch {
	case fl.IsZST():
		return zstOperand(fl)
	case op.kind == opRef:
		return fx.loadOperand(fx.projectField(placeRef{op.ref, op.layout}, i))
	case fl.Size == op.layout.Size && off == 0 && fl.BackendRepr.Kind == op.layout.BackendRepr.Kind:
		return retype(op, fl)
	case op.kind == opPair && fl.BackendRepr.Kind == layout.ReprScalar:
		r := op.layout.BackendRepr
		if off == 0 && fl.Size == r.A.Size() {
			return immOperand(op.a, fl)
		}
		if off == r.BOffset && fl.Size == r.B.Size() {
			return immOperand(op.b, fl)
		}
	}
	return fx.loadOperand(fx.projectField(fx.spill(op), i))
}

// deref turns a pointer operand into the place it points to (rustc
// OperandRef::deref).
func (fx *fnCx) deref(op operandRef) placeRef {
	pointee, ok := op.layout.Ty.BuiltinDeref(true)
	if !ok {
		if op.layout.Ty.IsBox() {
			pointee = op.layout.Ty.BoxedTy()
		} else {
			base.Bugf("codegen: deref of non-pointer %v", op.layout.Ty)
		}
	}
	pl := fx.layoutOf(pointee)
	if op.kind == opRef {
		op = fx.loadOperand(placeRef{op.ref, op.layout})
	}
	switch op.kind {
	case opImm:
		return placeRef{placeValue{ptr: op.a.lo, align: pl.Align}, pl}
	case opPair:
		return placeRef{placeValue{ptr: op.a.lo, meta: op.b.lo, align: pl.Align}, pl}
	}
	base.Bugf("codegen: deref of %v operand %d", op.layout.Ty, op.kind)
	return placeRef{}
}

// codegenOperand evaluates a MIR operand.
func (fx *fnCx) codegenOperand(o *mir.Operand) operandRef {
	switch o.Kind {
	case mir.OpCopy, mir.OpMove:
		return fx.codegenConsume(o.Place)
	case mir.OpConstant:
		return fx.evalConstOperand(o.Const)
	}
	b := mirutil.RuntimeChecksValue(fx.tcx, fx.crate, o.Checks)
	return immOperand(fx.boolConst(b), fx.layoutOf(ty.Types.Bool))
}

// codegenConsume reads a place as an operand, reading operand locals
// directly where the projections allow (rustc codegen_consume /
// maybe_codegen_consume_direct).
func (fx *fnCx) codegenConsume(p mir.Place) operandRef {
	lr := fx.locals[p.Local]
	if lr.kind == localOperand {
		op := fx.readOperandVars(lr, fx.localLayouts[p.Local])
		elems := p.Projection.Slice()
		for i, e := range elems {
			switch e.Kind {
			case mir.ProjField:
				op = fx.extractField(op, int(e.Field()))
				continue
			case mir.ProjOpaqueCast, mir.ProjUnwrapUnsafeBinder:
				op = retype(op, fx.layoutOf(fx.monomorphize(e.Ty)))
				continue
			case mir.ProjDeref:
				pl := fx.projectPlace(fx.deref(op), elems[i+1:])
				return fx.loadOperand(pl)
			}
			base.Bugf("codegen: projection %d of operand local %v", e.Kind, p.Local)
		}
		return op
	}
	return fx.loadOperand(fx.codegenPlace(p))
}

// boolConst returns the bool immediate b.
func (fx *fnCx) boolConst(b bool) val {
	var c int64
	if b {
		c = 1
	}
	return single(fx.fb.Iconst(backend.I8, c))
}

// usizeConst returns a usize immediate.
func (fx *fnCx) usizeConst(n int64) backend.Value { return fx.fb.Iconst(backend.I64, n) }
