package backend

import (
	"math"

	"cmd/compile/internal/ssa"
	"cmd/compile/internal/types"
)

// This file implements the integer and floating-point instructions.

// widx maps an integer type to a width index: 0 = 8, 1 = 16, 2 = 32, 3 = 64 bits.
func widx(t Type) int {
	switch t {
	case I8:
		return 0
	case I16:
		return 1
	case I32:
		return 2
	case I64, Ptr:
		return 3
	}
	bugf("%v is not an integer type", t)
	return 0
}

var widthType = [4]Type{I8, I16, I32, I64}

func (fb *FunctionBuilder) v1(op ssa.Op, t *types.Type, a *ssa.Value) *ssa.Value {
	return fb.blk().NewValue1(fb.pos, op, t, a)
}

func (fb *FunctionBuilder) v2(op ssa.Op, t *types.Type, a, b *ssa.Value) *ssa.Value {
	return fb.blk().NewValue2(fb.pos, op, t, a, b)
}

func (fb *FunctionBuilder) v3(op ssa.Op, t *types.Type, a, b, c *ssa.Value) *ssa.Value {
	return fb.blk().NewValue3(fb.pos, op, t, a, b, c)
}

// constInt returns the integer constant c of type t (truncated to t).
func (fb *FunctionBuilder) constInt(t Type, c int64) *ssa.Value {
	gt := goTypes[t]
	switch widx(t) {
	case 0:
		return fb.f.ConstInt8(gt, int8(c))
	case 1:
		return fb.f.ConstInt16(gt, int16(c))
	case 2:
		return fb.f.ConstInt32(gt, int32(c))
	}
	if t == Ptr {
		if c == 0 {
			return fb.f.ConstNil(gt)
		}
		return fb.v1(ssa.OpCopy, gt, fb.f.ConstInt64(goTypes[I64], c))
	}
	return fb.f.ConstInt64(gt, c)
}

// asInt returns v as an integer SSA value (converting booleans to 0/1).
func (fb *FunctionBuilder) asInt(v Value) *ssa.Value {
	if v.v.Type.IsBoolean() {
		return fb.v1(ssa.OpCvtBoolToUint8, goTypes[I8], v.v)
	}
	return v.v
}

// asBool returns v as a boolean SSA value (non-zero is true).
func (fb *FunctionBuilder) asBool(v Value) *ssa.Value {
	if v.v.Type.IsBoolean() {
		return v.v
	}
	if !v.t.IsInt() {
		bugf("condition of type %v", v.t)
	}
	return fb.v2(neqOps[widx(v.t)], tBool, v.v, fb.constInt(v.t, 0))
}

func boolVal(v *ssa.Value) Value { return Value{v, I8} }

func (fb *FunctionBuilder) checkInt(op string, vs ...Value) {
	for _, v := range vs {
		if !v.IsValid() || !v.t.IsInt() {
			bugf("%s: operand of type %v is not an integer", op, v.t)
		}
		if widx(v.t) != widx(vs[0].t) {
			bugf("%s: mismatched operand types %v and %v", op, vs[0].t, v.t)
		}
	}
}

func (fb *FunctionBuilder) checkFloat(op string, vs ...Value) {
	for _, v := range vs {
		if !v.IsValid() || !v.t.IsFloat() || v.t != vs[0].t {
			bugf("%s: bad float operand types", op)
		}
	}
}

var (
	addOps  = [4]ssa.Op{ssa.OpAdd8, ssa.OpAdd16, ssa.OpAdd32, ssa.OpAdd64}
	subOps  = [4]ssa.Op{ssa.OpSub8, ssa.OpSub16, ssa.OpSub32, ssa.OpSub64}
	mulOps  = [4]ssa.Op{ssa.OpMul8, ssa.OpMul16, ssa.OpMul32, ssa.OpMul64}
	udivOps = [4]ssa.Op{ssa.OpDiv8u, ssa.OpDiv16u, ssa.OpDiv32u, ssa.OpDiv64u}
	sdivOps = [4]ssa.Op{ssa.OpDiv8, ssa.OpDiv16, ssa.OpDiv32, ssa.OpDiv64}
	uremOps = [4]ssa.Op{ssa.OpMod8u, ssa.OpMod16u, ssa.OpMod32u, ssa.OpMod64u}
	sremOps = [4]ssa.Op{ssa.OpMod8, ssa.OpMod16, ssa.OpMod32, ssa.OpMod64}
	andOps  = [4]ssa.Op{ssa.OpAnd8, ssa.OpAnd16, ssa.OpAnd32, ssa.OpAnd64}
	orOps   = [4]ssa.Op{ssa.OpOr8, ssa.OpOr16, ssa.OpOr32, ssa.OpOr64}
	xorOps  = [4]ssa.Op{ssa.OpXor8, ssa.OpXor16, ssa.OpXor32, ssa.OpXor64}
	negOps  = [4]ssa.Op{ssa.OpNeg8, ssa.OpNeg16, ssa.OpNeg32, ssa.OpNeg64}
	comOps  = [4]ssa.Op{ssa.OpCom8, ssa.OpCom16, ssa.OpCom32, ssa.OpCom64}
	eqOps   = [4]ssa.Op{ssa.OpEq8, ssa.OpEq16, ssa.OpEq32, ssa.OpEq64}
	neqOps  = [4]ssa.Op{ssa.OpNeq8, ssa.OpNeq16, ssa.OpNeq32, ssa.OpNeq64}
	lessOps = [4]ssa.Op{ssa.OpLess8, ssa.OpLess16, ssa.OpLess32, ssa.OpLess64}
	lessUOp = [4]ssa.Op{ssa.OpLess8U, ssa.OpLess16U, ssa.OpLess32U, ssa.OpLess64U}
	leqOps  = [4]ssa.Op{ssa.OpLeq8, ssa.OpLeq16, ssa.OpLeq32, ssa.OpLeq64}
	leqUOp  = [4]ssa.Op{ssa.OpLeq8U, ssa.OpLeq16U, ssa.OpLeq32U, ssa.OpLeq64U}
	ctzOps  = [4]ssa.Op{ssa.OpCtz8, ssa.OpCtz16, ssa.OpCtz32, ssa.OpCtz64}
	bitLen  = [4]ssa.Op{ssa.OpBitLen8, ssa.OpBitLen16, ssa.OpBitLen32, ssa.OpBitLen64}
	rotlOps = [4]ssa.Op{ssa.OpRotateLeft8, ssa.OpRotateLeft16, ssa.OpRotateLeft32, ssa.OpRotateLeft64}

	// Shift ops indexed by [value width][amount width].
	shlOps = [4][4]ssa.Op{
		{ssa.OpLsh8x8, ssa.OpLsh8x16, ssa.OpLsh8x32, ssa.OpLsh8x64},
		{ssa.OpLsh16x8, ssa.OpLsh16x16, ssa.OpLsh16x32, ssa.OpLsh16x64},
		{ssa.OpLsh32x8, ssa.OpLsh32x16, ssa.OpLsh32x32, ssa.OpLsh32x64},
		{ssa.OpLsh64x8, ssa.OpLsh64x16, ssa.OpLsh64x32, ssa.OpLsh64x64},
	}
	shrUOps = [4][4]ssa.Op{
		{ssa.OpRsh8Ux8, ssa.OpRsh8Ux16, ssa.OpRsh8Ux32, ssa.OpRsh8Ux64},
		{ssa.OpRsh16Ux8, ssa.OpRsh16Ux16, ssa.OpRsh16Ux32, ssa.OpRsh16Ux64},
		{ssa.OpRsh32Ux8, ssa.OpRsh32Ux16, ssa.OpRsh32Ux32, ssa.OpRsh32Ux64},
		{ssa.OpRsh64Ux8, ssa.OpRsh64Ux16, ssa.OpRsh64Ux32, ssa.OpRsh64Ux64},
	}
	shrSOps = [4][4]ssa.Op{
		{ssa.OpRsh8x8, ssa.OpRsh8x16, ssa.OpRsh8x32, ssa.OpRsh8x64},
		{ssa.OpRsh16x8, ssa.OpRsh16x16, ssa.OpRsh16x32, ssa.OpRsh16x64},
		{ssa.OpRsh32x8, ssa.OpRsh32x16, ssa.OpRsh32x32, ssa.OpRsh32x64},
		{ssa.OpRsh64x8, ssa.OpRsh64x16, ssa.OpRsh64x32, ssa.OpRsh64x64},
	}

	// Extension ops indexed by [from width][to width].
	zextOps = [4][4]ssa.Op{
		{0, ssa.OpZeroExt8to16, ssa.OpZeroExt8to32, ssa.OpZeroExt8to64},
		{0, 0, ssa.OpZeroExt16to32, ssa.OpZeroExt16to64},
		{0, 0, 0, ssa.OpZeroExt32to64},
	}
	sextOps = [4][4]ssa.Op{
		{0, ssa.OpSignExt8to16, ssa.OpSignExt8to32, ssa.OpSignExt8to64},
		{0, 0, ssa.OpSignExt16to32, ssa.OpSignExt16to64},
		{0, 0, 0, ssa.OpSignExt32to64},
	}
	truncOps = [4][4]ssa.Op{
		1: {ssa.OpTrunc16to8},
		2: {ssa.OpTrunc32to8, ssa.OpTrunc32to16},
		3: {ssa.OpTrunc64to8, ssa.OpTrunc64to16, ssa.OpTrunc64to32},
	}
)

// Iconst returns the integer constant c of type t (truncated to t).
func (fb *FunctionBuilder) Iconst(t Type, c int64) Value {
	if !t.IsInt() {
		bugf("Iconst of type %v", t)
	}
	return Value{fb.constInt(t, c), t}
}

func (fb *FunctionBuilder) ibin(name string, ops *[4]ssa.Op, a, b Value) Value {
	fb.checkInt(name, a, b)
	return Value{fb.v2(ops[widx(a.t)], goTypes[a.t], fb.asInt(a), fb.asInt(b)), a.t}
}

// Iadd returns a+b (wrapping).
func (fb *FunctionBuilder) Iadd(a, b Value) Value { return fb.ibin("Iadd", &addOps, a, b) }

// Isub returns a-b (wrapping).
func (fb *FunctionBuilder) Isub(a, b Value) Value { return fb.ibin("Isub", &subOps, a, b) }

// Imul returns a*b (wrapping).
func (fb *FunctionBuilder) Imul(a, b Value) Value { return fb.ibin("Imul", &mulOps, a, b) }

// Udiv returns a/b unsigned. b == 0 traps (SIGFPE); callers check.
func (fb *FunctionBuilder) Udiv(a, b Value) Value { return fb.ibin("Udiv", &udivOps, a, b) }

// Sdiv returns a/b signed, truncating. b == 0 traps; MIN / -1 wraps to MIN.
func (fb *FunctionBuilder) Sdiv(a, b Value) Value { return fb.ibin("Sdiv", &sdivOps, a, b) }

// Urem returns a%b unsigned. b == 0 traps.
func (fb *FunctionBuilder) Urem(a, b Value) Value { return fb.ibin("Urem", &uremOps, a, b) }

// Srem returns a%b signed (sign of a). b == 0 traps; MIN % -1 is 0.
func (fb *FunctionBuilder) Srem(a, b Value) Value { return fb.ibin("Srem", &sremOps, a, b) }

// Band returns a&b.
func (fb *FunctionBuilder) Band(a, b Value) Value { return fb.ibin("Band", &andOps, a, b) }

// Bor returns a|b.
func (fb *FunctionBuilder) Bor(a, b Value) Value { return fb.ibin("Bor", &orOps, a, b) }

// Bxor returns a^b.
func (fb *FunctionBuilder) Bxor(a, b Value) Value { return fb.ibin("Bxor", &xorOps, a, b) }

// Ineg returns -a (wrapping).
func (fb *FunctionBuilder) Ineg(a Value) Value {
	fb.checkInt("Ineg", a)
	return Value{fb.v1(negOps[widx(a.t)], goTypes[a.t], fb.asInt(a)), a.t}
}

// Bnot returns ^a.
func (fb *FunctionBuilder) Bnot(a Value) Value {
	fb.checkInt("Bnot", a)
	return Value{fb.v1(comOps[widx(a.t)], goTypes[a.t], fb.asInt(a)), a.t}
}

func (fb *FunctionBuilder) shift(name string, ops *[4][4]ssa.Op, a, amt Value) Value {
	fb.checkInt(name, a)
	fb.checkInt(name, amt)
	v := fb.v2(ops[widx(a.t)][widx(amt.t)], goTypes[a.t], fb.asInt(a), fb.asInt(amt))
	v.AuxInt = 1 // bounded: the amount is less than the width
	return Value{v, a.t}
}

// Ishl returns a << amt. amt (any integer type) must be less than the
// width of a; Rust's masking is the frontend's job.
func (fb *FunctionBuilder) Ishl(a, amt Value) Value { return fb.shift("Ishl", &shlOps, a, amt) }

// Ushr returns a >> amt, logical. amt must be less than the width of a.
func (fb *FunctionBuilder) Ushr(a, amt Value) Value { return fb.shift("Ushr", &shrUOps, a, amt) }

// Sshr returns a >> amt, arithmetic. amt must be less than the width of a.
func (fb *FunctionBuilder) Sshr(a, amt Value) Value { return fb.shift("Sshr", &shrSOps, a, amt) }

func (fb *FunctionBuilder) shlc(a *ssa.Value, t Type, c int64) *ssa.Value {
	v := fb.v2(shlOps[widx(t)][3], goTypes[t], a, fb.constInt(I64, c))
	v.AuxInt = 1
	return v
}

func (fb *FunctionBuilder) shrc(a *ssa.Value, t Type, c int64) *ssa.Value {
	v := fb.v2(shrUOps[widx(t)][3], goTypes[t], a, fb.constInt(I64, c))
	v.AuxInt = 1
	return v
}

func (fb *FunctionBuilder) sarc(a *ssa.Value, t Type, c int64) *ssa.Value {
	v := fb.v2(shrSOps[widx(t)][3], goTypes[t], a, fb.constInt(I64, c))
	v.AuxInt = 1
	return v
}

// Icmp compares a and b; the result is an I8 that is 0 or 1.
func (fb *FunctionBuilder) Icmp(cc IntCC, a, b Value) Value {
	fb.checkInt("Icmp", a, b)
	w := widx(a.t)
	x, y := fb.asInt(a), fb.asInt(b)
	var v *ssa.Value
	switch cc {
	case IntEq:
		v = fb.v2(eqOps[w], tBool, x, y)
	case IntNe:
		v = fb.v2(neqOps[w], tBool, x, y)
	case IntSLt:
		v = fb.v2(lessOps[w], tBool, x, y)
	case IntSLe:
		v = fb.v2(leqOps[w], tBool, x, y)
	case IntSGt:
		v = fb.v2(lessOps[w], tBool, y, x)
	case IntSGe:
		v = fb.v2(leqOps[w], tBool, y, x)
	case IntULt:
		v = fb.v2(lessUOp[w], tBool, x, y)
	case IntULe:
		v = fb.v2(leqUOp[w], tBool, x, y)
	case IntUGt:
		v = fb.v2(lessUOp[w], tBool, y, x)
	case IntUGe:
		v = fb.v2(leqUOp[w], tBool, y, x)
	default:
		bugf("Icmp: bad condition %d", cc)
	}
	return boolVal(v)
}

// Select returns a if cond is non-zero, else b. a and b have the same type.
func (fb *FunctionBuilder) Select(cond, a, b Value) Value {
	if a.t != b.t && !compatible(a.t, b.t) {
		bugf("Select: mismatched types %v and %v", a.t, b.t)
	}
	c := fb.asBool(cond)
	switch {
	case a.t.IsFloat():
		it := I64
		if a.t == F32 {
			it = I32
		}
		ai, bi := fb.bitcast(it, a), fb.bitcast(it, b)
		r := fb.v3(ssa.OpCondSelect, goTypes[it], ai, bi, c)
		return Value{fb.bitcast(a.t, Value{r, it}), a.t}
	case a.t == I8:
		x := fb.v1(ssa.OpZeroExt8to32, goTypes[I32], fb.asInt(a))
		y := fb.v1(ssa.OpZeroExt8to32, goTypes[I32], fb.asInt(b))
		r := fb.v3(ssa.OpCondSelect, goTypes[I32], x, y, c)
		return Value{fb.v1(ssa.OpTrunc32to8, goTypes[I8], r), I8}
	}
	return Value{fb.v3(ssa.OpCondSelect, goTypes[a.t], fb.asInt(a), fb.asInt(b), c), a.t}
}

// Uextend zero-extends v to the wider (or equal) integer type t.
func (fb *FunctionBuilder) Uextend(t Type, v Value) Value {
	return fb.extend("Uextend", &zextOps, t, v)
}

// Sextend sign-extends v to the wider (or equal) integer type t.
func (fb *FunctionBuilder) Sextend(t Type, v Value) Value {
	return fb.extend("Sextend", &sextOps, t, v)
}

func (fb *FunctionBuilder) extend(name string, ops *[4][4]ssa.Op, t Type, v Value) Value {
	fb.checkInt(name, v)
	if !t.IsInt() {
		bugf("%s to %v", name, t)
	}
	from, to := widx(v.t), widx(t)
	if from > to {
		bugf("%s from %v to narrower %v", name, v.t, t)
	}
	x := fb.asInt(v)
	if from == to {
		return Value{fb.retype(x, v.t, t), t}
	}
	return Value{fb.v1(ops[from][to], goTypes[t], x), t}
}

// Ireduce truncates v to the narrower (or equal) integer type t.
func (fb *FunctionBuilder) Ireduce(t Type, v Value) Value {
	fb.checkInt("Ireduce", v)
	if !t.IsInt() {
		bugf("Ireduce to %v", t)
	}
	from, to := widx(v.t), widx(t)
	if from < to {
		bugf("Ireduce from %v to wider %v", v.t, t)
	}
	x := fb.asInt(v)
	if from == to {
		return Value{fb.retype(x, v.t, t), t}
	}
	return Value{fb.v1(truncOps[from][to], goTypes[t], x), t}
}

// retype relabels a same-width integer value (I64 <-> Ptr).
func (fb *FunctionBuilder) retype(x *ssa.Value, from, to Type) *ssa.Value {
	if from == to {
		return x
	}
	return fb.v1(ssa.OpCopy, goTypes[to], x)
}

// PtrToInt converts a pointer to an I64.
func (fb *FunctionBuilder) PtrToInt(v Value) Value {
	if v.t != Ptr && v.t != I64 {
		bugf("PtrToInt of %v", v.t)
	}
	return Value{fb.retype(v.v, v.t, I64), I64}
}

// IntToPtr converts an I64 to a pointer.
func (fb *FunctionBuilder) IntToPtr(v Value) Value {
	if v.t != Ptr && v.t != I64 {
		bugf("IntToPtr of %v", v.t)
	}
	return Value{fb.retype(v.v, v.t, Ptr), Ptr}
}

// toWidth zero- or sign-extends (or truncates) x of type from to type to.
func (fb *FunctionBuilder) toWidth(x *ssa.Value, from, to Type, signed bool) *ssa.Value {
	f, t := widx(from), widx(to)
	switch {
	case f == t:
		return fb.retype(x, from, to)
	case f < t && signed:
		return fb.v1(sextOps[f][t], goTypes[to], x)
	case f < t:
		return fb.v1(zextOps[f][t], goTypes[to], x)
	}
	return fb.v1(truncOps[f][t], goTypes[to], x)
}

// Bswap reverses the bytes of v.
func (fb *FunctionBuilder) Bswap(v Value) Value {
	fb.checkInt("Bswap", v)
	x := fb.asInt(v)
	switch widx(v.t) {
	case 0:
		return Value{x, v.t}
	case 1:
		return Value{fb.v1(ssa.OpBswap16, goTypes[v.t], x), v.t}
	case 2:
		return Value{fb.v1(ssa.OpBswap32, goTypes[v.t], x), v.t}
	}
	return Value{fb.v1(ssa.OpBswap64, goTypes[v.t], x), v.t}
}

// Clz counts leading zero bits (the width for 0). The result has v's type.
func (fb *FunctionBuilder) Clz(v Value) Value {
	fb.checkInt("Clz", v)
	w := widx(v.t)
	l := fb.v1(bitLen[w], goTypes[I64], fb.asInt(v)) // BitLen produces int
	l = fb.v1(ssa.OpCopy, types.Types[types.TINT], l)
	r := fb.v2(ssa.OpSub64, goTypes[I64], fb.constInt(I64, v.t.Bits()), l)
	return Value{fb.toWidth(r, I64, v.t, false), v.t}
}

// Ctz counts trailing zero bits (the width for 0). The result has v's type.
func (fb *FunctionBuilder) Ctz(v Value) Value {
	fb.checkInt("Ctz", v)
	w := widx(v.t)
	r := fb.v1(ctzOps[w], types.Types[types.TINT], fb.asInt(v))
	return Value{fb.toWidth(r, I64, v.t, false), v.t}
}

// Popcnt counts the set bits of v (with a portable sequence: POPCNT is not
// part of baseline x86-64). The result has v's type.
func (fb *FunctionBuilder) Popcnt(v Value) Value {
	fb.checkInt("Popcnt", v)
	t := I32
	if widx(v.t) == 3 {
		t = I64
	}
	x := fb.toWidth(fb.asInt(v), v.t, t, false)
	m1, m2, m4, h := int64(0x55555555), int64(0x33333333), int64(0x0f0f0f0f), int64(0x01010101)
	if t == I64 {
		m1, m2, m4, h = 0x5555555555555555, 0x3333333333333333, 0x0f0f0f0f0f0f0f0f, 0x0101010101010101
	}
	w := widx(t)
	gt := goTypes[t]
	c := func(k int64) *ssa.Value { return fb.constInt(t, k) }
	x = fb.v2(subOps[w], gt, x, fb.v2(andOps[w], gt, fb.shrc(x, t, 1), c(m1)))
	x = fb.v2(addOps[w], gt, fb.v2(andOps[w], gt, x, c(m2)), fb.v2(andOps[w], gt, fb.shrc(x, t, 2), c(m2)))
	x = fb.v2(andOps[w], gt, fb.v2(addOps[w], gt, x, fb.shrc(x, t, 4)), c(m4))
	x = fb.shrc(fb.v2(mulOps[w], gt, x, c(h)), t, t.Bits()-8)
	return Value{fb.toWidth(x, t, v.t, false), v.t}
}

// Rotl rotates v left by amt bits (modulo the width; any integer type).
func (fb *FunctionBuilder) Rotl(v, amt Value) Value {
	fb.checkInt("Rotl", v)
	fb.checkInt("Rotl", amt)
	return Value{fb.v2(rotlOps[widx(v.t)], goTypes[v.t], fb.asInt(v), fb.asInt(amt)), v.t}
}

// Rotr rotates v right by amt bits (modulo the width).
func (fb *FunctionBuilder) Rotr(v, amt Value) Value {
	fb.checkInt("Rotr", v)
	fb.checkInt("Rotr", amt)
	n := fb.v1(negOps[widx(amt.t)], goTypes[amt.t], fb.asInt(amt))
	return Value{fb.v2(rotlOps[widx(v.t)], goTypes[v.t], fb.asInt(v), n), v.t}
}

// Bitrev reverses the bits of v.
func (fb *FunctionBuilder) Bitrev(v Value) Value {
	fb.checkInt("Bitrev", v)
	t := I32
	if widx(v.t) == 3 {
		t = I64
	}
	x := fb.toWidth(fb.asInt(v), v.t, t, false)
	w := widx(t)
	gt := goTypes[t]
	masks := []int64{0x55555555, 0x33333333, 0x0f0f0f0f}
	if t == I64 {
		masks = []int64{0x5555555555555555, 0x3333333333333333, 0x0f0f0f0f0f0f0f0f}
	}
	for i, m := range masks {
		s := int64(1) << i
		mc := fb.constInt(t, m)
		hi := fb.v2(andOps[w], gt, fb.shrc(x, t, s), mc)
		lo := fb.shlc(fb.v2(andOps[w], gt, x, mc), t, s)
		x = fb.v2(orOps[w], gt, hi, lo)
	}
	if t == I64 {
		x = fb.v1(ssa.OpBswap64, gt, x)
	} else {
		x = fb.v1(ssa.OpBswap32, gt, x)
	}
	if b := v.t.Bits(); b < 32 {
		x = fb.shrc(x, t, 32-b)
	}
	return Value{fb.toWidth(x, t, v.t, false), v.t}
}

// Umulhi returns the high half of the unsigned product a*b.
func (fb *FunctionBuilder) Umulhi(a, b Value) Value {
	fb.checkInt("Umulhi", a, b)
	return fb.mulhi(a, b, false)
}

// Smulhi returns the high half of the signed product a*b.
func (fb *FunctionBuilder) Smulhi(a, b Value) Value {
	fb.checkInt("Smulhi", a, b)
	return fb.mulhi(a, b, true)
}

func (fb *FunctionBuilder) mulhi(a, b Value, signed bool) Value {
	t := a.t
	x, y := fb.asInt(a), fb.asInt(b)
	switch widx(t) {
	case 3:
		op := ssa.OpHmul64u
		if signed {
			op = ssa.OpHmul64
		}
		return Value{fb.v2(op, goTypes[t], x, y), t}
	case 2:
		op := ssa.OpHmul32u
		if signed {
			op = ssa.OpHmul32
		}
		return Value{fb.v2(op, goTypes[t], x, y), t}
	}
	wx, wy := fb.toWidth(x, t, I32, signed), fb.toWidth(y, t, I32, signed)
	p := fb.v2(ssa.OpMul32, goTypes[I32], wx, wy)
	return Value{fb.toWidth(fb.shrc(p, I32, t.Bits()), I32, t, false), t}
}

// UmulWide returns the full unsigned product of a and b as (high, low)
// halves of a's type.
func (fb *FunctionBuilder) UmulWide(a, b Value) (hi, lo Value) {
	fb.checkInt("UmulWide", a, b)
	t := a.t
	if widx(t) == 3 {
		tup := types.NewTuple(goTypes[I64], goTypes[I64])
		m := fb.v2(ssa.OpMul64uhilo, tup, fb.asInt(a), fb.asInt(b))
		return Value{fb.retype(fb.v1(ssa.OpSelect0, goTypes[I64], m), I64, t), t},
			Value{fb.retype(fb.v1(ssa.OpSelect1, goTypes[I64], m), I64, t), t}
	}
	return fb.Umulhi(a, b), fb.Imul(a, b)
}

// SmulWide returns the full signed product of a and b as (high, low).
func (fb *FunctionBuilder) SmulWide(a, b Value) (hi, lo Value) {
	fb.checkInt("SmulWide", a, b)
	return fb.Smulhi(a, b), fb.Imul(a, b)
}

// AddCarry returns a + b + carryIn and the carry out; carryIn must be 0 or
// 1 (any integer type), carryOut is an I8 0/1. Chained AddCarry calls
// compose multi-word additions.
func (fb *FunctionBuilder) AddCarry(a, b, carryIn Value) (sum, carryOut Value) {
	fb.checkInt("AddCarry", a, b)
	fb.checkInt("AddCarry", carryIn)
	t := a.t
	c := fb.toWidth(fb.asInt(carryIn), carryIn.t, I64, false)
	if widx(t) == 3 {
		tup := types.NewTuple(goTypes[I64], goTypes[I64])
		r := fb.v3(ssa.OpAdd64carry, tup, fb.asInt(a), fb.asInt(b), c)
		s := fb.v1(ssa.OpSelect0, goTypes[I64], r)
		co := fb.v1(ssa.OpSelect1, goTypes[I64], r)
		return Value{fb.retype(s, I64, t), t}, Value{fb.toWidth(co, I64, I8, false), I8}
	}
	x := fb.toWidth(fb.asInt(a), t, I64, false)
	y := fb.toWidth(fb.asInt(b), t, I64, false)
	s := fb.v2(ssa.OpAdd64, goTypes[I64], fb.v2(ssa.OpAdd64, goTypes[I64], x, y), c)
	co := fb.shrc(s, I64, t.Bits())
	return Value{fb.toWidth(s, I64, t, false), t}, Value{fb.toWidth(co, I64, I8, false), I8}
}

// SubBorrow returns a - b - borrowIn and the borrow out (I8 0/1).
func (fb *FunctionBuilder) SubBorrow(a, b, borrowIn Value) (diff, borrowOut Value) {
	fb.checkInt("SubBorrow", a, b)
	fb.checkInt("SubBorrow", borrowIn)
	t := a.t
	c := fb.toWidth(fb.asInt(borrowIn), borrowIn.t, I64, false)
	if widx(t) == 3 {
		tup := types.NewTuple(goTypes[I64], goTypes[I64])
		r := fb.v3(ssa.OpSub64borrow, tup, fb.asInt(a), fb.asInt(b), c)
		d := fb.v1(ssa.OpSelect0, goTypes[I64], r)
		bo := fb.v1(ssa.OpSelect1, goTypes[I64], r)
		return Value{fb.retype(d, I64, t), t}, Value{fb.toWidth(bo, I64, I8, false), I8}
	}
	x := fb.toWidth(fb.asInt(a), t, I64, false)
	y := fb.toWidth(fb.asInt(b), t, I64, false)
	d := fb.v2(ssa.OpSub64, goTypes[I64], fb.v2(ssa.OpSub64, goTypes[I64], x, y), c)
	bo := fb.shrc(d, I64, 63)
	return Value{fb.toWidth(d, I64, t, false), t}, Value{fb.toWidth(bo, I64, I8, false), I8}
}

// signBit returns whether x (of type t) is negative.
func (fb *FunctionBuilder) isNeg(x *ssa.Value, t Type) *ssa.Value {
	return fb.v2(lessOps[widx(t)], tBool, x, fb.constInt(t, 0))
}

// UaddOverflow returns a+b (wrapping) and whether unsigned overflow occurred.
func (fb *FunctionBuilder) UaddOverflow(a, b Value) (sum, overflow Value) {
	s := fb.Iadd(a, b)
	return s, boolVal(fb.v2(lessUOp[widx(a.t)], tBool, s.v, fb.asInt(a)))
}

// SaddOverflow returns a+b (wrapping) and whether signed overflow occurred.
func (fb *FunctionBuilder) SaddOverflow(a, b Value) (sum, overflow Value) {
	s := fb.Iadd(a, b)
	w, gt := widx(a.t), goTypes[a.t]
	x := fb.v2(andOps[w], gt, fb.v2(xorOps[w], gt, s.v, fb.asInt(a)), fb.v2(xorOps[w], gt, s.v, fb.asInt(b)))
	return s, boolVal(fb.isNeg(x, a.t))
}

// UsubOverflow returns a-b (wrapping) and whether unsigned overflow
// (borrow) occurred.
func (fb *FunctionBuilder) UsubOverflow(a, b Value) (diff, overflow Value) {
	d := fb.Isub(a, b)
	return d, boolVal(fb.v2(lessUOp[widx(a.t)], tBool, fb.asInt(a), fb.asInt(b)))
}

// SsubOverflow returns a-b (wrapping) and whether signed overflow occurred.
func (fb *FunctionBuilder) SsubOverflow(a, b Value) (diff, overflow Value) {
	d := fb.Isub(a, b)
	w, gt := widx(a.t), goTypes[a.t]
	x := fb.v2(andOps[w], gt, fb.v2(xorOps[w], gt, fb.asInt(a), fb.asInt(b)), fb.v2(xorOps[w], gt, fb.asInt(a), d.v))
	return d, boolVal(fb.isNeg(x, a.t))
}

// UmulOverflow returns a*b (wrapping) and whether unsigned overflow occurred.
func (fb *FunctionBuilder) UmulOverflow(a, b Value) (prod, overflow Value) {
	fb.checkInt("UmulOverflow", a, b)
	t := a.t
	x, y := fb.asInt(a), fb.asInt(b)
	switch widx(t) {
	case 3:
		tup := types.NewTuple(goTypes[I64], tBool)
		m := fb.v2(ssa.OpMul64uover, tup, x, y)
		return Value{fb.retype(fb.v1(ssa.OpSelect0, goTypes[I64], m), I64, t), t}, boolVal(fb.v1(ssa.OpSelect1, tBool, m))
	case 2:
		p := fb.v2(ssa.OpMul64, goTypes[I64], fb.toWidth(x, t, I64, false), fb.toWidth(y, t, I64, false))
		o := fb.v2(ssa.OpNeq64, tBool, fb.shrc(p, I64, 32), fb.constInt(I64, 0))
		return Value{fb.toWidth(p, I64, t, false), t}, boolVal(o)
	}
	p := fb.v2(ssa.OpMul32, goTypes[I32], fb.toWidth(x, t, I32, false), fb.toWidth(y, t, I32, false))
	o := fb.v2(ssa.OpNeq32, tBool, fb.shrc(p, I32, t.Bits()), fb.constInt(I32, 0))
	return Value{fb.toWidth(p, I32, t, false), t}, boolVal(o)
}

// SmulOverflow returns a*b (wrapping) and whether signed overflow occurred.
func (fb *FunctionBuilder) SmulOverflow(a, b Value) (prod, overflow Value) {
	fb.checkInt("SmulOverflow", a, b)
	t := a.t
	x, y := fb.asInt(a), fb.asInt(b)
	switch widx(t) {
	case 3:
		lo := fb.v2(ssa.OpMul64, goTypes[t], x, y)
		hi := fb.v2(ssa.OpHmul64, goTypes[I64], x, y)
		o := fb.v2(ssa.OpNeq64, tBool, hi, fb.sarc(fb.retype(lo, t, I64), I64, 63))
		return Value{lo, t}, boolVal(o)
	case 2:
		p := fb.v2(ssa.OpMul64, goTypes[I64], fb.toWidth(x, t, I64, true), fb.toWidth(y, t, I64, true))
		lo := fb.toWidth(p, I64, t, false)
		o := fb.v2(ssa.OpNeq64, tBool, fb.toWidth(lo, t, I64, true), p)
		return Value{lo, t}, boolVal(o)
	}
	p := fb.v2(ssa.OpMul32, goTypes[I32], fb.toWidth(x, t, I32, true), fb.toWidth(y, t, I32, true))
	lo := fb.toWidth(p, I32, t, false)
	o := fb.v2(ssa.OpNeq32, tBool, fb.toWidth(lo, t, I32, true), p)
	return Value{lo, t}, boolVal(o)
}

// Floating point.

// Fconst32 returns an F32 constant.
func (fb *FunctionBuilder) Fconst32(c float32) Value {
	return Value{fb.f.ConstFloat32(goTypes[F32], float64(c)), F32}
}

// Fconst64 returns an F64 constant.
func (fb *FunctionBuilder) Fconst64(c float64) Value {
	return Value{fb.f.ConstFloat64(goTypes[F64], c), F64}
}

func (fb *FunctionBuilder) fbin(name string, op32, op64 ssa.Op, a, b Value) Value {
	fb.checkFloat(name, a, b)
	op := op64
	if a.t == F32 {
		op = op32
	}
	return Value{fb.v2(op, goTypes[a.t], a.v, b.v), a.t}
}

// Fadd returns a+b.
func (fb *FunctionBuilder) Fadd(a, b Value) Value {
	return fb.fbin("Fadd", ssa.OpAdd32F, ssa.OpAdd64F, a, b)
}

// Fsub returns a-b.
func (fb *FunctionBuilder) Fsub(a, b Value) Value {
	return fb.fbin("Fsub", ssa.OpSub32F, ssa.OpSub64F, a, b)
}

// Fmul returns a*b.
func (fb *FunctionBuilder) Fmul(a, b Value) Value {
	return fb.fbin("Fmul", ssa.OpMul32F, ssa.OpMul64F, a, b)
}

// Fdiv returns a/b.
func (fb *FunctionBuilder) Fdiv(a, b Value) Value {
	return fb.fbin("Fdiv", ssa.OpDiv32F, ssa.OpDiv64F, a, b)
}

// Fneg returns -a (flips the sign bit, also of NaNs).
func (fb *FunctionBuilder) Fneg(a Value) Value {
	fb.checkFloat("Fneg", a)
	op := ssa.OpNeg64F
	if a.t == F32 {
		op = ssa.OpNeg32F
	}
	return Value{fb.v1(op, goTypes[a.t], a.v), a.t}
}

func signMask(t Type) (Type, int64) {
	if t == F32 {
		return I32, int64(-1) << 31
	}
	return I64, math.MinInt64
}

// Fabs returns |a| (clears the sign bit).
func (fb *FunctionBuilder) Fabs(a Value) Value {
	fb.checkFloat("Fabs", a)
	it, sm := signMask(a.t)
	x := fb.bitcast(it, a)
	x = fb.v2(andOps[widx(it)], goTypes[it], x, fb.constInt(it, ^sm))
	return Value{fb.bitcast(a.t, Value{x, it}), a.t}
}

// Copysign returns a with the sign of b.
func (fb *FunctionBuilder) Copysign(a, b Value) Value {
	fb.checkFloat("Copysign", a, b)
	it, sm := signMask(a.t)
	w, gt := widx(it), goTypes[it]
	x := fb.v2(andOps[w], gt, fb.bitcast(it, a), fb.constInt(it, ^sm))
	y := fb.v2(andOps[w], gt, fb.bitcast(it, b), fb.constInt(it, sm))
	return Value{fb.bitcast(a.t, Value{fb.v2(orOps[w], gt, x, y), it}), a.t}
}

// Sqrt returns the square root of a.
func (fb *FunctionBuilder) Sqrt(a Value) Value {
	fb.checkFloat("Sqrt", a)
	op := ssa.OpSqrt
	if a.t == F32 {
		op = ssa.OpSqrt32
	}
	return Value{fb.v1(op, goTypes[a.t], a.v), a.t}
}

// Fcmp compares a and b; the result is an I8 that is 0 or 1.
func (fb *FunctionBuilder) Fcmp(cc FloatCC, a, b Value) Value {
	fb.checkFloat("Fcmp", a, b)
	eq, ne, lt, le := ssa.OpEq64F, ssa.OpNeq64F, ssa.OpLess64F, ssa.OpLeq64F
	if a.t == F32 {
		eq, ne, lt, le = ssa.OpEq32F, ssa.OpNeq32F, ssa.OpLess32F, ssa.OpLeq32F
	}
	x, y := a.v, b.v
	c2 := func(op ssa.Op, p, q *ssa.Value) *ssa.Value { return fb.v2(op, tBool, p, q) }
	not := func(v *ssa.Value) *ssa.Value { return fb.v1(ssa.OpNot, tBool, v) }
	uno := func() *ssa.Value { return fb.v2(ssa.OpOrB, tBool, c2(ne, x, x), c2(ne, y, y)) }
	var v *ssa.Value
	switch cc {
	case FloatEq:
		v = c2(eq, x, y)
	case FloatUne:
		v = c2(ne, x, y)
	case FloatLt:
		v = c2(lt, x, y)
	case FloatLe:
		v = c2(le, x, y)
	case FloatGt:
		v = c2(lt, y, x)
	case FloatGe:
		v = c2(le, y, x)
	case FloatUge:
		v = not(c2(lt, x, y))
	case FloatUgt:
		v = not(c2(le, x, y))
	case FloatUle:
		v = not(c2(lt, y, x))
	case FloatUlt:
		v = not(c2(le, y, x))
	case FloatUno:
		v = uno()
	case FloatOrd:
		v = not(uno())
	case FloatUeq:
		v = fb.v2(ssa.OpOrB, tBool, c2(eq, x, y), uno())
	case FloatNe:
		v = fb.v2(ssa.OpAndB, tBool, c2(ne, x, y), not(uno()))
	default:
		bugf("Fcmp: bad condition %d", cc)
	}
	return boolVal(v)
}

// Fpromote converts an F32 to F64.
func (fb *FunctionBuilder) Fpromote(a Value) Value {
	if a.t != F32 {
		bugf("Fpromote of %v", a.t)
	}
	return Value{fb.v1(ssa.OpCvt32Fto64F, goTypes[F64], a.v), F64}
}

// Fdemote converts an F64 to F32 (rounding to nearest).
func (fb *FunctionBuilder) Fdemote(a Value) Value {
	if a.t != F64 {
		bugf("Fdemote of %v", a.t)
	}
	return Value{fb.v1(ssa.OpCvt64Fto32F, goTypes[F32], a.v), F32}
}

// Bitcast reinterprets the bits of v as type t of the same size.
func (fb *FunctionBuilder) Bitcast(t Type, v Value) Value {
	if t.Size() != v.t.Size() {
		bugf("Bitcast from %v to %v", v.t, t)
	}
	if t.IsFloat() == v.t.IsFloat() {
		if t.IsFloat() {
			return v
		}
		return Value{fb.retype(fb.asInt(v), v.t, t), t}
	}
	return Value{fb.bitcast(t, v), t}
}

// bitcast moves bits between the integer and float register files.
func (fb *FunctionBuilder) bitcast(t Type, v Value) *ssa.Value {
	x := v.v
	if !v.t.IsFloat() {
		x = fb.asInt(v)
	}
	switch {
	case v.t == F64 && t.IsInt():
		return fb.v1(ssa.OpAMD64MOVQf2i, goTypes[I64], x)
	case v.t == F32 && t.IsInt():
		return fb.v1(ssa.OpAMD64MOVLf2i, goTypes[I32], x)
	case t == F64:
		return fb.v1(ssa.OpAMD64MOVQi2f, goTypes[F64], x)
	case t == F32:
		return fb.v1(ssa.OpAMD64MOVLi2f, goTypes[F32], x)
	}
	bugf("bitcast from %v to %v", v.t, t)
	return nil
}

// cvtF2I64 truncates float x toward zero to a signed 64-bit integer; out of
// range inputs give an unspecified value.
func (fb *FunctionBuilder) cvtF2I64(x Value) *ssa.Value {
	if x.t == F32 {
		return fb.v1(ssa.OpCvt32Fto64, goTypes[I64], x.v)
	}
	return fb.v1(ssa.OpCvt64Fto64, goTypes[I64], x.v)
}

func (fb *FunctionBuilder) fconst(t Type, c float64) *ssa.Value {
	if t == F32 {
		return fb.f.ConstFloat32(goTypes[F32], c)
	}
	return fb.f.ConstFloat64(goTypes[F64], c)
}

// cvtF2U64 truncates float x toward zero to an unsigned 64-bit integer for
// inputs in [0, 2^64); other inputs give an unspecified value.
func (fb *FunctionBuilder) cvtF2U64(x Value) *ssa.Value {
	two63 := fb.fconst(x.t, 9223372036854775808.0)
	sub := ssa.OpSub64F
	lt := ssa.OpLess64F
	if x.t == F32 {
		sub, lt = ssa.OpSub32F, ssa.OpLess32F
	}
	small := fb.cvtF2I64(x)
	bigF := Value{fb.v2(sub, goTypes[x.t], x.v, two63), x.t}
	big := fb.v2(ssa.OpXor64, goTypes[I64], fb.cvtF2I64(bigF), fb.constInt(I64, math.MinInt64))
	isSmall := fb.v2(lt, tBool, x.v, two63)
	return fb.v3(ssa.OpCondSelect, goTypes[I64], small, big, isSmall)
}

// FcvtToSint converts float v to the signed integer type t, truncating.
// Out-of-range inputs and NaN give an unspecified value (Rust
// to_int_unchecked); see FcvtToSintSat for Rust's `as`.
func (fb *FunctionBuilder) FcvtToSint(t Type, v Value) Value {
	fb.checkFloat("FcvtToSint", v)
	return Value{fb.toWidth(fb.cvtF2I64(v), I64, t, false), t}
}

// FcvtToUint converts float v to the unsigned integer type t, truncating.
// Out-of-range inputs and NaN give an unspecified value.
func (fb *FunctionBuilder) FcvtToUint(t Type, v Value) Value {
	fb.checkFloat("FcvtToUint", v)
	if widx(t) == 3 {
		return Value{fb.retype(fb.cvtF2U64(v), I64, t), t}
	}
	return Value{fb.toWidth(fb.cvtF2I64(v), I64, t, false), t}
}

// FcvtToSintSat converts float v to the signed integer type t with Rust
// `as` semantics: truncation, NaN gives 0, out-of-range values saturate.
func (fb *FunctionBuilder) FcvtToSintSat(t Type, v Value) Value {
	fb.checkFloat("FcvtToSintSat", v)
	bits := t.Bits()
	lo := -math.Ldexp(1, int(bits-1))
	hi := math.Ldexp(1, int(bits-1))
	r := fb.cvtF2I64(v)
	le := ssa.OpLeq64F
	ne := ssa.OpNeq64F
	if v.t == F32 {
		le, ne = ssa.OpLeq32F, ssa.OpNeq32F
	}
	min := int64(-1) << (bits - 1)
	max := ^min
	tooSmall := fb.v1(ssa.OpNot, tBool, fb.v2(le, tBool, fb.fconst(v.t, lo), v.v))
	r = fb.v3(ssa.OpCondSelect, goTypes[I64], fb.constInt(I64, min), r, tooSmall)
	tooBig := fb.v2(le, tBool, fb.fconst(v.t, hi), v.v)
	r = fb.v3(ssa.OpCondSelect, goTypes[I64], fb.constInt(I64, max), r, tooBig)
	nan := fb.v2(ne, tBool, v.v, v.v)
	r = fb.v3(ssa.OpCondSelect, goTypes[I64], fb.constInt(I64, 0), r, nan)
	return Value{fb.toWidth(r, I64, t, false), t}
}

// FcvtToUintSat converts float v to the unsigned integer type t with Rust
// `as` semantics: truncation, NaN and negative values give 0, values above
// the maximum saturate.
func (fb *FunctionBuilder) FcvtToUintSat(t Type, v Value) Value {
	fb.checkFloat("FcvtToUintSat", v)
	bits := t.Bits()
	hi := math.Ldexp(1, int(bits))
	var r *ssa.Value
	if bits == 64 {
		r = fb.cvtF2U64(v)
	} else {
		r = fb.cvtF2I64(v)
	}
	le := ssa.OpLeq64F
	if v.t == F32 {
		le = ssa.OpLeq32F
	}
	max := int64(-1)
	if bits < 64 {
		max = int64(1)<<bits - 1
	}
	// !(v > -1) covers NaN, -inf and values truncating below zero.
	notAboveM1 := fb.v1(ssa.OpNot, tBool, fb.v2(ssa.OpLess64F, tBool, fb.f.ConstFloat64(goTypes[F64], -1), fb.promoted(v)))
	r = fb.v3(ssa.OpCondSelect, goTypes[I64], fb.constInt(I64, 0), r, notAboveM1)
	tooBig := fb.v2(le, tBool, fb.fconst(v.t, hi), v.v)
	r = fb.v3(ssa.OpCondSelect, goTypes[I64], fb.constInt(I64, max), r, tooBig)
	return Value{fb.toWidth(r, I64, t, false), t}
}

// promoted returns float v as an F64 SSA value.
func (fb *FunctionBuilder) promoted(v Value) *ssa.Value {
	if v.t == F32 {
		return fb.v1(ssa.OpCvt32Fto64F, goTypes[F64], v.v)
	}
	return v.v
}

// FcvtFromSint converts the signed integer v to float type t (rounding to
// nearest).
func (fb *FunctionBuilder) FcvtFromSint(t Type, v Value) Value {
	fb.checkInt("FcvtFromSint", v)
	if !t.IsFloat() {
		bugf("FcvtFromSint to %v", t)
	}
	x := fb.toWidth(fb.asInt(v), v.t, I64, true)
	op := ssa.OpCvt64to64F
	if t == F32 {
		op = ssa.OpCvt64to32F
	}
	return Value{fb.v1(op, goTypes[t], x), t}
}

// FcvtFromUint converts the unsigned integer v to float type t (rounding
// to nearest).
func (fb *FunctionBuilder) FcvtFromUint(t Type, v Value) Value {
	fb.checkInt("FcvtFromUint", v)
	if !t.IsFloat() {
		bugf("FcvtFromUint to %v", t)
	}
	op := ssa.OpCvt64to64F
	add := ssa.OpAdd64F
	if t == F32 {
		op, add = ssa.OpCvt64to32F, ssa.OpAdd32F
	}
	x := fb.toWidth(fb.asInt(v), v.t, I64, false)
	if widx(v.t) < 3 {
		return Value{fb.v1(op, goTypes[t], x), t}
	}
	// Values with the top bit set: halve (keeping the low bit for correct
	// rounding), convert and double.
	direct := fb.v1(op, goTypes[t], x)
	half := fb.v2(ssa.OpOr64, goTypes[I64], fb.shrc(x, I64, 1), fb.v2(ssa.OpAnd64, goTypes[I64], x, fb.constInt(I64, 1)))
	hc := fb.v1(op, goTypes[t], half)
	doubled := fb.v2(add, goTypes[t], hc, hc)
	neg := fb.isNeg(x, I64)
	return fb.Select(boolVal(neg), Value{doubled, t}, Value{direct, t})
}

// Rounding and other float operations without a baseline x86-64
// instruction (ROUNDSD needs SSE4.1, FMA needs FMA3) call libm, which
// picks the best implementation at run time.

func (fb *FunctionBuilder) libm(name64, name32 string, args ...Value) Value {
	t := args[0].t
	fb.checkFloat(name64, args...)
	name := name64
	if t == F32 {
		name = name32
	}
	params := make([]Param, len(args))
	for i := range params {
		params[i] = Scalar(t)
	}
	sym := fb.m.DeclareFunc(name, NewSignature(CCall, params, []Type{t}, false), Global, Default)
	return fb.Call(sym, args...)[0]
}

// Floor rounds toward negative infinity (libm floor/floorf).
func (fb *FunctionBuilder) Floor(a Value) Value { return fb.libm("floor", "floorf", a) }

// Ceil rounds toward positive infinity (libm ceil/ceilf).
func (fb *FunctionBuilder) Ceil(a Value) Value { return fb.libm("ceil", "ceilf", a) }

// Trunc rounds toward zero (libm trunc/truncf).
func (fb *FunctionBuilder) Trunc(a Value) Value { return fb.libm("trunc", "truncf", a) }

// Round rounds to nearest, ties away from zero (libm round/roundf).
func (fb *FunctionBuilder) Round(a Value) Value { return fb.libm("round", "roundf", a) }

// Nearest rounds to nearest, ties to even (libm roundeven/roundevenf).
func (fb *FunctionBuilder) Nearest(a Value) Value { return fb.libm("roundeven", "roundevenf", a) }

// Fma returns a*b+c with a single rounding (libm fma/fmaf).
func (fb *FunctionBuilder) Fma(a, b, c Value) Value { return fb.libm("fma", "fmaf", a, b, c) }

// Fmin returns the minimum of a and b, ignoring a NaN operand (libm
// fmin/fminf; Rust's f64::min).
func (fb *FunctionBuilder) Fmin(a, b Value) Value { return fb.libm("fmin", "fminf", a, b) }

// Fmax returns the maximum of a and b, ignoring a NaN operand (libm
// fmax/fmaxf; Rust's f64::max).
func (fb *FunctionBuilder) Fmax(a, b Value) Value { return fb.libm("fmax", "fmaxf", a, b) }
