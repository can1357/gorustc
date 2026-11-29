package codegen

import (
	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// This file is a port of rustc_codegen_ssa/src/mir/rvalue.rs.

// codegenRvalue evaluates rv into the memory place dest (rustc
// codegen_rvalue).
func (fx *fnCx) codegenRvalue(dest placeRef, rv mir.Rvalue) {
	switch rv := rv.(type) {
	case *mir.Use:
		fx.storeOperand(fx.codegenOperand(&rv.Operand), dest)
		return
	case *mir.Cast:
		if rv.Kind.Kind == mir.CastPointerCoercion && rv.Kind.Coercion.Kind == ty.Unsize &&
			dest.layout.BackendRepr.Kind != layout.ReprScalarPair && dest.layout.BackendRepr.Kind != layout.ReprScalar {
			fx.coerceUnsizedInto(fx.codegenOperand(&rv.Operand), dest)
			return
		}
		if rv.Kind.Kind == mir.CastTransmute {
			fx.transmuteInto(fx.codegenOperand(&rv.Operand), dest)
			return
		}
	case *mir.Repeat:
		fx.codegenRepeat(dest, rv)
		return
	case *mir.Aggregate:
		fx.codegenAggregate(dest, rv)
		return
	}
	fx.storeOperand(fx.codegenRvalueOperand(rv, dest.layout), dest)
}

// codegenRvalueOperand evaluates rv to an operand of layout l (rustc
// codegen_rvalue_operand).
func (fx *fnCx) codegenRvalueOperand(rv mir.Rvalue, l layout.TyAndLayout) operandRef {
	switch rv := rv.(type) {
	case *mir.Use:
		return fx.codegenOperand(&rv.Operand)
	case *mir.CopyForDeref:
		return fx.codegenConsume(rv.Place)
	case *mir.Reborrow:
		return retype(fx.codegenConsume(rv.Place), l)
	case *mir.WrapUnsafeBinder:
		return retype(fx.codegenOperand(&rv.Operand), l)
	case *mir.Ref:
		return fx.addressOf(fx.codegenPlace(rv.Place), l)
	case *mir.RawPtr:
		return fx.addressOf(fx.codegenPlace(rv.Place), l)
	case *mir.Cast:
		return fx.codegenCast(rv, fx.codegenOperand(&rv.Operand), l)
	case *mir.BinaryOp:
		a := fx.codegenOperand(&rv.Lhs)
		b := fx.codegenOperand(&rv.Rhs)
		return fx.codegenBinop(rv.Op, a, b, l)
	case *mir.UnaryOp:
		return fx.codegenUnop(rv.Op, fx.codegenOperand(&rv.Operand), l)
	case *mir.Discriminant:
		return immOperand(fx.codegenGetDiscr(fx.codegenConsumeForDiscr(rv.Place), l), l)
	case *mir.ThreadLocalRef:
		return fx.threadLocalRefOperand(rv.Def, l.Ty)
	case *mir.Aggregate:
		if l.IsZST() {
			for i := range rv.Operands {
				fx.codegenOperand(&rv.Operands[i])
			}
			return zstOperand(l)
		}
		if op, ok := fx.aggregateOperand(rv, l); ok {
			return op
		}
	case *mir.Repeat:
		if l.IsZST() {
			return zstOperand(l)
		}
	}
	tmp := fx.newSlot(l)
	fx.codegenRvalue(tmp, rv)
	return fx.loadOperand(tmp)
}

// addressOf returns the pointer to a place as an operand of pointer
// layout l (thin, or wide with the place's metadata).
func (fx *fnCx) addressOf(pl placeRef, l layout.TyAndLayout) operandRef {
	if pl.meta.IsValid() {
		return pairOperand(single(pl.ptr), single(pl.meta), l)
	}
	return immOperand(single(pl.ptr), l)
}

// aggregateOperand builds a struct/tuple/closure aggregate of Scalar or
// ScalarPair layout directly from its operands when each non-ZST field
// maps onto one component.
func (fx *fnCx) aggregateOperand(rv *mir.Aggregate, l layout.TyAndLayout) (operandRef, bool) {
	k := rv.Kind
	switch k.Kind {
	case mir.AggTuple, mir.AggClosure:
	case mir.AggAdt:
		if !(k.Def.IsValid() && l.Ty.Kind() == ty.Adt && l.Ty.AdtDef().IsStruct()) {
			return operandRef{}, false
		}
	case mir.AggRawPtr:
		data := fx.codegenOperand(&rv.Operands[0])
		meta := fx.codegenOperand(&rv.Operands[1])
		if meta.kind == opZST {
			return immOperand(data.immediate(), l), true
		}
		return pairOperand(data.immediate(), fx.immOf(meta), l), true
	default:
		return operandRef{}, false
	}
	r := l.BackendRepr
	slots := [2]int{-1, -1}
	pairField := -1
	for i := range rv.Operands {
		fl := fx.lcx.FieldOf(l, i)
		if fl.IsZST() {
			continue
		}
		off := l.Fields.Offset(i)
		switch {
		case fl.Size == l.Size && fl.BackendRepr.Kind == r.Kind:
			if pairField >= 0 || slots[0] >= 0 || slots[1] >= 0 {
				return operandRef{}, false
			}
			pairField = i
		case fl.BackendRepr.Kind == layout.ReprScalar && off == 0 && fl.Size == r.A.Size() && slots[0] < 0:
			slots[0] = i
		case r.Kind == layout.ReprScalarPair && fl.BackendRepr.Kind == layout.ReprScalar && off == r.BOffset && fl.Size == r.B.Size() && slots[1] < 0:
			slots[1] = i
		default:
			return operandRef{}, false
		}
	}
	ops := make([]operandRef, len(rv.Operands))
	for i := range rv.Operands {
		ops[i] = fx.codegenOperand(&rv.Operands[i])
	}
	if pairField >= 0 {
		return retype(fx.loadIfRef(ops[pairField]), l), true
	}
	switch r.Kind {
	case layout.ReprScalar:
		if slots[0] < 0 {
			return operandRef{}, false
		}
		return immOperand(fx.immOf(ops[slots[0]]), l), true
	case layout.ReprScalarPair:
		if slots[0] < 0 || slots[1] < 0 {
			return operandRef{}, false
		}
		return pairOperand(fx.immOf(ops[slots[0]]), fx.immOf(ops[slots[1]]), l), true
	}
	return operandRef{}, false
}

// loadIfRef loads an in-memory operand of immediate/pair layout.
func (fx *fnCx) loadIfRef(op operandRef) operandRef {
	if op.kind == opRef {
		return fx.loadOperand(placeRef{op.ref, op.layout})
	}
	return op
}

// immOf returns the immediate of an operand, loading it if needed.
func (fx *fnCx) immOf(op operandRef) val { return fx.loadIfRef(op).immediate() }

// codegenAggregate stores an aggregate into dest field by field, then sets
// the discriminant (rustc codegen_rvalue for Aggregate).
func (fx *fnCx) codegenAggregate(dest placeRef, rv *mir.Aggregate) {
	k := rv.Kind
	vdest := dest
	variant := mir.VariantIdx(0)
	active := mir.NoField
	switch k.Kind {
	case mir.AggAdt:
		variant = k.Variant
		// The active field only exists for unions (rustc asserts so).
		if l := dest.layout.Ty; l.Kind() == ty.Adt && l.AdtDef().IsUnion() {
			active = k.ActiveField
		}
		vdest = placeRef{dest.placeValue, fx.lcx.ForVariantOf(dest.layout, int(variant))}
	case mir.AggRawPtr:
		fx.storeOperand(fx.codegenRvalueOperand(rv, dest.layout), dest)
		return
	}
	for i := range rv.Operands {
		op := fx.codegenOperand(&rv.Operands[i])
		if op.layout.IsZST() {
			continue
		}
		fi := i
		if active != mir.NoField {
			fi = int(active)
		}
		var f placeRef
		if k.Kind == mir.AggArray {
			f = fx.projectIndex(vdest, fx.usizeConst(int64(fi)))
		} else {
			f = fx.projectField(vdest, fi)
		}
		fx.storeOperand(op, f)
	}
	if k.Kind == mir.AggAdt || k.Kind == mir.AggCoroutine {
		fx.codegenSetDiscr(dest, variant)
	}
}

// codegenRepeat stores `[op; n]` into dest.
func (fx *fnCx) codegenRepeat(dest placeRef, rv *mir.Repeat) {
	op := fx.codegenOperand(&rv.Operand)
	count := rv.Count
	if count.Flags()&(ty.HasParam|ty.HasAlias) != 0 || count.Kind() == ty.ConstUnevaluated {
		count = mirutil.MonomorphizeConst(fx.tcx, fx.inst, codegenEnv, count)
	}
	n, ok := count.TryToTargetUsize()
	if !ok {
		base.Bugf("codegen: repeat count %v is not evaluated", count)
	}
	if n == 0 || op.layout.IsZST() {
		return
	}
	el := op.layout
	size := int64(el.Size) * int64(n)
	// Bytes, or a value of all-zero bytes: memset.
	if op.kind == opImm && !op.a.wide() {
		v := op.a.lo
		if v.Type() == backend.I8 {
			fx.fb.Memset(dest.ptr, v, size)
			return
		}
	}
	if c := rv.Operand.Constant(); c != nil && fx.isZeroConst(c, el) {
		fx.fb.Memset(dest.ptr, fx.fb.Iconst(backend.I8, 0), size)
		return
	}
	if n <= 4 {
		for i := range n {
			fx.storeOperand(op, placeRef{placeValue{ptr: fx.ptrAdd(dest.ptr, int64(i)*int64(el.Size)), align: el.Align}, el})
		}
		return
	}
	// A loop over the elements.
	fb := fx.fb
	idx := fb.DeclareVar(backend.I64)
	fb.Def(idx, fx.i64c(0))
	head, body, exit := fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock()
	fb.Jump(head)
	fb.SwitchToBlock(head)
	i := fb.Use(idx)
	fb.Brif(fb.Icmp(backend.IntULt, i, fx.i64c(int64(n))), body, exit)
	fb.SwitchToBlock(body)
	i = fb.Use(idx)
	p := fb.IntToPtr(fb.Iadd(fb.PtrToInt(dest.ptr), fb.Imul(i, fx.i64c(int64(el.Size)))))
	fx.storeOperand(op, placeRef{placeValue{ptr: p, align: el.Align}, el})
	fb.Def(idx, fb.Iadd(i, fx.i64c(1)))
	fb.Jump(head)
	fb.SwitchToBlock(exit)
}

// isZeroConst reports whether a constant's bytes are all zero.
func (fx *fnCx) isZeroConst(c *mir.ConstOperand, l layout.TyAndLayout) bool {
	v, err := mirutil.ConstEval(fx.tcx, fx.monoConst(c.Const), codegenEnv, c.Span)
	if err != nil {
		return false
	}
	switch v.Kind {
	case mir.ConstValScalar:
		return !v.Scalar.IsPtr && v.Scalar.Int.Data().IsZero()
	case mir.ConstValIndirect:
		a := fx.tcx.GlobalAlloc(v.AllocId)
		if a.Kind != mir.GlobalMemory || !a.Memory.Provenance.IsEmpty() {
			return false
		}
		end := v.Offset + l.Size.Bytes()
		if end > a.Memory.Size() {
			return false
		}
		for _, b := range a.Memory.Bytes[v.Offset:end] {
			if b != 0 {
				return false
			}
		}
		return true
	}
	return false
}

// codegenConsumeForDiscr returns the value whose discriminant is read: an
// operand local's value, or (without loading it) the place in memory.
func (fx *fnCx) codegenConsumeForDiscr(p mir.Place) operandRef {
	if fx.locals[p.Local].kind == localOperand && !p.IsIndirectFirstProjection() {
		return fx.codegenConsume(p)
	}
	pl := fx.codegenPlace(p)
	return operandRef{kind: opRef, ref: pl.placeValue, layout: pl.layout}
}

// codegenGetDiscr reads the discriminant of the enum value op as a value
// of the integer layout castTo (rustc codegen_get_discr).
func (fx *fnCx) codegenGetDiscr(op operandRef, castTo layout.TyAndLayout) val {
	l := op.layout
	cs := castTo.BackendRepr.A
	if l.IsUninhabited() {
		return fx.scalarConst(cs, base.Uint128{})
	}
	switch l.Variants.Kind {
	case layout.VariantsSingle:
		return fx.scalarConst(cs, fx.discrForVariant(l.Ty, mir.VariantIdx(l.Variants.Index)))
	case layout.VariantsEmpty:
		return fx.scalarConst(cs, base.Uint128{})
	}
	ts := l.Variants.Tag
	var tag val
	if op.kind == opRef {
		tagPl := fx.projectField(placeRef{op.ref, l}, l.Variants.TagField)
		tag = fx.loadScalar(ts, tagPl.ptr, 0)
	} else {
		tag = fx.extractField(op, l.Variants.TagField).immediate()
	}
	enc := l.Variants.TagEncoding
	if enc.Kind == layout.TagDirect {
		signed := ts.Value.Kind == layout.PrimInt && ts.Value.Signed && !ts.IsBool()
		return fx.intCast(tag, ts.Value, cs.Value, signed)
	}
	// Niche: decode the variant index.
	tagPrim := ts.Value
	if tagPrim.Kind == layout.PrimPointer {
		tag = single(fx.fb.PtrToInt(tag.lo))
		tagPrim = layout.IntPrim(layout.I64, false)
	}
	tagS := layout.UnitScalar(tagPrim)
	relMax := uint64(enc.NicheVariantsEnd - enc.NicheVariantsStart)
	nicheStart := fx.scalarConst(tagS, enc.NicheStart)
	var isNiche backend.Value
	var tagged val
	if relMax == 0 {
		isNiche = fx.cmpInt(backend.IntEq, tag, nicheStart)
		tagged = fx.scalarConst(cs, base.U128From64(uint64(enc.NicheVariantsStart)))
	} else {
		rel := fx.intSub(tag, nicheStart)
		isNiche = fx.cmpInt(backend.IntULe, rel, fx.scalarConst(tagS, base.U128From64(relMax)))
		tagged = fx.intCast(rel, tagPrim, cs.Value, false)
		if enc.NicheVariantsStart != 0 {
			tagged = fx.intAdd(tagged, fx.scalarConst(cs, base.U128From64(uint64(enc.NicheVariantsStart))))
		}
	}
	untagged := fx.scalarConst(cs, base.U128From64(uint64(enc.UntaggedVariant)))
	return fx.selectVal(isNiche, tagged, untagged)
}

// selectVal returns c ? a : b.
func (fx *fnCx) selectVal(c backend.Value, a, b val) val {
	if a.wide() {
		return fx.wsel(c, a, b)
	}
	return single(fx.fb.Select(c, a.lo, b.lo))
}

// cmpInt compares two integers of equal width.
func (fx *fnCx) cmpInt(cc backend.IntCC, a, b val) backend.Value {
	if a.wide() {
		return fx.wcmp(cc, a, b)
	}
	return fx.fb.Icmp(cc, a.lo, b.lo)
}

func (fx *fnCx) intSub(a, b val) val {
	if a.wide() {
		return fx.wsub(a, b)
	}
	return single(fx.fb.Isub(a.lo, b.lo))
}

func (fx *fnCx) intAdd(a, b val) val {
	if a.wide() {
		return fx.wadd(a, b)
	}
	return single(fx.fb.Iadd(a.lo, b.lo))
}

// intCast converts an integer (or pointer) between primitive widths
// (rustc intcast); signed selects sign extension.
func (fx *fnCx) intCast(v val, from, to layout.Primitive, signed bool) val {
	tt, twide := primType(to, fx.span)
	fb := fx.fb
	if v.wide() {
		if twide {
			return v
		}
		r := v.lo
		if tt.Size() < 8 {
			r = fb.Ireduce(tt, r)
		}
		if tt == backend.Ptr {
			r = fb.IntToPtr(r)
		}
		return single(r)
	}
	if twide {
		return fx.wfromInt(v.lo, signed)
	}
	x := v.lo
	if x.Type() == backend.Ptr {
		x = fb.PtrToInt(x)
	}
	it := tt
	if it == backend.Ptr {
		it = backend.I64
	}
	switch {
	case x.Type().Size() < it.Size() && signed:
		x = fb.Sextend(it, x)
	case x.Type().Size() < it.Size():
		x = fb.Uextend(it, x)
	case x.Type().Size() > it.Size():
		x = fb.Ireduce(it, x)
	}
	if tt == backend.Ptr {
		x = fb.IntToPtr(x)
	}
	return single(x)
}
