package backend

import (
	"cmd/compile/internal/ir"
	"cmd/compile/internal/ssa"
	"cmd/compile/internal/types"
)

// This file implements memory access: loads, stores, stack slots, symbol
// addresses, block copies and atomics.

// offPtr returns addr+off as a pointer SSA value.
func (fb *FunctionBuilder) offPtr(addr Value, off int64) *ssa.Value {
	if addr.t != Ptr && addr.t != I64 {
		bugf("address of type %v", addr.t)
	}
	if off == 0 {
		return addr.v
	}
	return fb.blk().NewValue1I(fb.pos, ssa.OpOffPtr, goTypes[Ptr], off, addr.v)
}

// Load loads a value of type t from addr+off. The address need not be
// aligned.
func (fb *FunctionBuilder) Load(t Type, addr Value, off int64) Value {
	if t == InvalidType || t >= numTypes {
		bugf("Load of invalid type")
	}
	p := fb.offPtr(addr, off)
	return Value{fb.v2(ssa.OpLoad, goTypes[t], p, fb.mem()), t}
}

// Store stores val at addr+off. The address need not be aligned.
func (fb *FunctionBuilder) Store(val, addr Value, off int64) {
	p := fb.offPtr(addr, off)
	x := val.v
	if val.t.IsInt() {
		x = fb.asInt(val)
	}
	st := fb.blk().NewValue3A(fb.pos, ssa.OpStore, types.TypeMem, goTypes[val.t], p, x, fb.mem())
	fb.setMem(st)
}

// StackSlot is a block of the function's stack frame.
type StackSlot struct {
	n     *ir.Name
	align int64 // requested alignment if larger than the frame guarantees
}

// maxFrameAlign is the alignment the frame layout guarantees for slots
// (the stack pointer is 16-byte aligned in the function body).
const maxFrameAlign = 16

// CreateStackSlot reserves size bytes of stack with the given alignment (a
// power of two). Alignments above 16 are satisfied by over-allocating and
// aligning the address in StackAddr. Frames may be many megabytes; the
// generated prologue does not probe the stack.
func (fb *FunctionBuilder) CreateStackSlot(size, align int64) StackSlot {
	if align <= 0 || align&(align-1) != 0 || size < 0 {
		bugf("CreateStackSlot: bad size %d / alignment %d", size, align)
	}
	fa := min(align, maxFrameAlign)
	sz := size
	if align > maxFrameAlign {
		sz += align - maxFrameAlign
	}
	if sz == 0 {
		sz = 1
	}
	fb.slots++
	n := fb.fn.NewLocal(fb.pos, localSym("~s", fb.slots), memBlock(types.RoundUp(sz, fa), fa))
	n.SetAddrtaken(true)
	n.SetNonMergeable(true)
	n.SetUsed(true)
	n.SetEsc(ir.EscNever)
	return StackSlot{n: n, align: align}
}

// StackAddr returns the address of slot plus off.
func (fb *FunctionBuilder) StackAddr(slot StackSlot, off int64) Value {
	if slot.n == nil || slot.n.Curfn != fb.fn {
		bugf("StackAddr: slot of another function")
	}
	a := fb.blk().NewValue2A(fb.pos, ssa.OpLocalAddr, goTypes[Ptr], slot.n, fb.sp, fb.mem())
	if slot.align > maxFrameAlign {
		m := slot.align - 1
		x := fb.v2(ssa.OpAdd64, goTypes[I64], fb.v1(ssa.OpCopy, goTypes[I64], a), fb.constInt(I64, m))
		x = fb.v2(ssa.OpAnd64, goTypes[I64], x, fb.constInt(I64, ^m))
		a = fb.v1(ssa.OpCopy, goTypes[Ptr], x)
	}
	return Value{fb.offPtr(Value{a, Ptr}, off), Ptr}
}

// SymbolAddr returns the address of sym plus off. Locally bound symbols are
// addressed PC-relatively, others through the GOT.
func (fb *FunctionBuilder) SymbolAddr(sym *Symbol, off int64) Value {
	if sym.m != fb.m {
		bugf("SymbolAddr: %s belongs to another module", sym.name)
	}
	a := fb.blk().NewValue1A(fb.pos, ssa.OpAddr, goTypes[Ptr], sym.lsym, fb.sb)
	if !sym.lsym.Local() {
		// An opaque no-op keeps the address from being folded into memory
		// operands, so the assembler rewrites only LEAQ sym(SB) into a GOT
		// load into the destination register.
		a = fb.v2(ssa.OpConvert, goTypes[Ptr], a, fb.mem())
	}
	return Value{fb.offPtr(Value{a, Ptr}, off), Ptr}
}

// libcFunc returns the module's declaration of a libc memory function.
func (fb *FunctionBuilder) libcFunc(name string) *Symbol {
	sig := memFuncSigs[name]
	return fb.m.DeclareFunc(name, sig, Global, Default)
}

var memFuncSigs = map[string]*Signature{
	"memcpy":  {Conv: CCall, Params: []Param{Scalar(Ptr), Scalar(Ptr), Scalar(I64)}, Results: []Type{Ptr}},
	"memmove": {Conv: CCall, Params: []Param{Scalar(Ptr), Scalar(Ptr), Scalar(I64)}, Results: []Type{Ptr}},
	"memset":  {Conv: CCall, Params: []Param{Scalar(Ptr), Scalar(I32), Scalar(I64)}, Results: []Type{Ptr}},
}

// Inline thresholds for constant-size block operations.
const (
	inlineCopyMax    = 256
	inlineMoveMax    = 16 // the Move lowering reads everything before writing up to 16 bytes
	inlineZeroMax    = 256
	inlineSetByteMax = 64
)

func (fb *FunctionBuilder) move(dst, from Value, n int64) {
	mv := fb.blk().NewValue3I(fb.pos, ssa.OpMove, types.TypeMem, n, dst.v, from.v, fb.mem())
	mv.Aux = memBlock(n, 1)
	fb.setMem(mv)
}

// Memcpy copies n bytes from src to dst; the regions must not overlap.
// Small sizes are copied inline, larger ones call libc memcpy.
func (fb *FunctionBuilder) Memcpy(dst, from Value, n int64) {
	if n <= 0 {
		return
	}
	if n <= inlineCopyMax {
		fb.move(dst, from, n)
		return
	}
	fb.Call(fb.libcFunc("memcpy"), dst, from, fb.Iconst(I64, n))
}

// Memmove copies n bytes from src to dst; the regions may overlap.
func (fb *FunctionBuilder) Memmove(dst, from Value, n int64) {
	if n <= 0 {
		return
	}
	if n <= inlineMoveMax {
		fb.move(dst, from, n)
		return
	}
	fb.Call(fb.libcFunc("memmove"), dst, from, fb.Iconst(I64, n))
}

// MemcpyDyn copies size (I64) bytes from src to dst (non-overlapping) by
// calling libc memcpy.
func (fb *FunctionBuilder) MemcpyDyn(dst, from, size Value) {
	fb.Call(fb.libcFunc("memcpy"), dst, from, fb.sizeArg(size))
}

// MemmoveDyn copies size bytes from src to dst (possibly overlapping) by
// calling libc memmove.
func (fb *FunctionBuilder) MemmoveDyn(dst, from, size Value) {
	fb.Call(fb.libcFunc("memmove"), dst, from, fb.sizeArg(size))
}

func (fb *FunctionBuilder) sizeArg(size Value) Value {
	fb.checkInt("size", size)
	return fb.Uextend(I64, size)
}

// Memset sets n bytes at dst to the low byte of b (an integer value).
// Constant small sizes are stored inline, others call libc memset.
func (fb *FunctionBuilder) Memset(dst, b Value, n int64) {
	fb.checkInt("Memset", b)
	if n <= 0 {
		return
	}
	bv := fb.Ireduce(I8, b)
	if c := bv.v; c.Op == ssa.OpConst8 && c.AuxInt == 0 && n <= inlineZeroMax {
		z := fb.blk().NewValue2I(fb.pos, ssa.OpZero, types.TypeMem, n, dst.v, fb.mem())
		z.Aux = memBlock(n, 1)
		fb.setMem(z)
		return
	}
	if n <= inlineSetByteMax {
		w := fb.Imul(fb.Uextend(I64, bv), fb.Iconst(I64, 0x0101010101010101))
		var off int64
		for ; off+8 <= n; off += 8 {
			fb.Store(w, dst, off)
		}
		for _, t := range []Type{I32, I16, I8} {
			if off+t.Size() <= n {
				fb.Store(fb.Ireduce(t, w), dst, off)
				off += t.Size()
			}
		}
		return
	}
	fb.Call(fb.libcFunc("memset"), dst, fb.Uextend(I32, bv), fb.Iconst(I64, n))
}

// MemsetDyn sets size bytes at dst to the low byte of b by calling libc
// memset.
func (fb *FunctionBuilder) MemsetDyn(dst, b, size Value) {
	fb.checkInt("MemsetDyn", b)
	fb.Call(fb.libcFunc("memset"), dst, fb.Uextend(I32, fb.Ireduce(I8, b)), fb.sizeArg(size))
}

// Atomics. Atomic operations work on naturally aligned 8-, 16-, 32- and
// 64-bit integers (and Ptr). On x86-64 every read-modify-write is
// sequentially consistent; orderings only affect loads, stores and fences.

func checkAtomicType(t Type) {
	if !t.IsInt() {
		bugf("atomic operation on %v", t)
	}
}

func (fb *FunctionBuilder) tuple(t Type) *types.Type {
	return types.NewTuple(goTypes[t], types.TypeMem)
}

// selectMem splits a (value, mem) tuple, updating the memory state.
func (fb *FunctionBuilder) selectMem(tup *ssa.Value, t Type) Value {
	fb.setMem(fb.v1(ssa.OpSelect1, types.TypeMem, tup))
	return Value{fb.v1(ssa.OpSelect0, goTypes[t], tup), t}
}

// AtomicLoad atomically loads a t from addr.
func (fb *FunctionBuilder) AtomicLoad(t Type, addr Value, ord Ordering) Value {
	checkAtomicType(t)
	ops := [4]ssa.Op{ssa.OpAtomicLoad8, ssa.OpAtomicLoad16, ssa.OpAtomicLoad32, ssa.OpAtomicLoad64}
	return fb.selectMem(fb.v2(ops[widx(t)], fb.tuple(t), addr.v, fb.mem()), t)
}

// AtomicStore atomically stores val at addr. SeqCst stores use XCHG;
// weaker orderings are plain stores (x86-64 is TSO), still ordered with
// respect to all other memory operations of the function.
func (fb *FunctionBuilder) AtomicStore(val, addr Value, ord Ordering) {
	checkAtomicType(val.t)
	if ord != SeqCst {
		fb.Store(val, addr, 0)
		return
	}
	ops := [4]ssa.Op{ssa.OpAtomicStore8, ssa.OpAtomicStore16, ssa.OpAtomicStore32, ssa.OpAtomicStore64}
	st := fb.v3(ops[widx(val.t)], types.TypeMem, addr.v, fb.asInt(val), fb.mem())
	fb.setMem(st)
}

// AtomicCmpXchg atomically replaces *addr by new if it equals expected. It
// returns the previous contents and whether the exchange happened (I8 0/1).
func (fb *FunctionBuilder) AtomicCmpXchg(addr, expected, new Value, success, failure Ordering) (old, ok Value) {
	fb.checkInt("AtomicCmpXchg", expected, new)
	t := expected.t
	ops := [4]ssa.Op{ssa.OpAtomicCompareAndSwapOld8, ssa.OpAtomicCompareAndSwapOld16, ssa.OpAtomicCompareAndSwapOld32, ssa.OpAtomicCompareAndSwapOld64}
	x := fb.asInt(expected)
	tup := fb.blk().NewValue4(fb.pos, ops[widx(t)], fb.tuple(t), addr.v, x, fb.asInt(new), fb.mem())
	old = fb.selectMem(tup, t)
	return old, boolVal(fb.v2(eqOps[widx(t)], tBool, old.v, x))
}

// AtomicRMW atomically applies op to *addr and val and returns the
// previous contents of *addr.
func (fb *FunctionBuilder) AtomicRMW(op AtomicRMWOp, addr, val Value, ord Ordering) Value {
	checkAtomicType(val.t)
	t := val.t
	w := widx(t)
	switch op {
	case AtomicXchg:
		ops := [4]ssa.Op{ssa.OpAtomicExchange8, ssa.OpAtomicExchange16, ssa.OpAtomicExchange32, ssa.OpAtomicExchange64}
		return fb.selectMem(fb.v3(ops[w], fb.tuple(t), addr.v, fb.asInt(val), fb.mem()), t)
	case AtomicAdd, AtomicSub:
		if w >= 2 {
			d := val
			if op == AtomicSub {
				d = fb.Ineg(val)
			}
			o := ssa.OpAtomicAdd32
			if w == 3 {
				o = ssa.OpAtomicAdd64
			}
			// AtomicAdd returns the new value.
			nv := fb.selectMem(fb.v3(o, fb.tuple(t), addr.v, fb.asInt(d), fb.mem()), t)
			return fb.Isub(nv, d)
		}
	}
	return fb.casLoop(op, addr, val)
}

// casLoop implements an atomic read-modify-write with a compare-and-swap
// loop.
func (fb *FunctionBuilder) casLoop(op AtomicRMWOp, addr, val Value) Value {
	t := val.t
	oldVar := fb.DeclareVar(t)
	fb.Def(oldVar, fb.AtomicLoad(t, addr, Relaxed))
	loop := fb.newInternalBlock(ssa.BlockPlain)
	exit := fb.newInternalBlock(ssa.BlockPlain)
	fb.blk().AddEdgeTo(loop)
	fb.setCur(loop)
	old := fb.Use(oldVar)
	var nv Value
	switch op {
	case AtomicAdd:
		nv = fb.Iadd(old, val)
	case AtomicSub:
		nv = fb.Isub(old, val)
	case AtomicAnd:
		nv = fb.Band(old, val)
	case AtomicNand:
		nv = fb.Bnot(fb.Band(old, val))
	case AtomicOr:
		nv = fb.Bor(old, val)
	case AtomicXor:
		nv = fb.Bxor(old, val)
	case AtomicSMax:
		nv = fb.Select(fb.Icmp(IntSGt, old, val), old, val)
	case AtomicSMin:
		nv = fb.Select(fb.Icmp(IntSLt, old, val), old, val)
	case AtomicUMax:
		nv = fb.Select(fb.Icmp(IntUGt, old, val), old, val)
	case AtomicUMin:
		nv = fb.Select(fb.Icmp(IntULt, old, val), old, val)
	default:
		bugf("AtomicRMW: bad operation %d", op)
	}
	prev, ok := fb.AtomicCmpXchg(addr, old, nv, SeqCst, SeqCst)
	fb.Def(oldVar, prev)
	b := fb.blk()
	b.Kind = ssa.BlockIf
	b.SetControl(fb.asBool(ok))
	b.AddEdgeTo(exit)
	b.AddEdgeTo(loop)
	b.Likely = ssa.BranchLikely
	fb.setCur(exit)
	return fb.Use(oldVar)
}

// Fence emits a memory fence: SeqCst is MFENCE; Acquire, Release and
// AcqRel only constrain compiler reordering (x86-64 is TSO).
func (fb *FunctionBuilder) Fence(ord Ordering) {
	v := fb.v1(ssa.OpMemFence, types.TypeMem, fb.mem())
	if ord == SeqCst {
		v.AuxInt = 1
	}
	fb.setMem(v)
}

// SpinLoopHint emits PAUSE.
func (fb *FunctionBuilder) SpinLoopHint() {
	fb.setMem(fb.v1(ssa.OpSpinHint, types.TypeMem, fb.mem()))
}

// VolatileLoad loads a t from addr as a volatile access: it is not merged
// with, or reordered across, other memory operations. (It is an atomic
// load, which may still be removed if its result is unused.)
func (fb *FunctionBuilder) VolatileLoad(t Type, addr Value) Value {
	if t.IsFloat() {
		it := I32
		if t == F64 {
			it = I64
		}
		return fb.Bitcast(t, fb.AtomicLoad(it, addr, Relaxed))
	}
	return fb.AtomicLoad(t, addr, Relaxed)
}

// VolatileStore stores val at addr as a volatile access that is never
// removed or merged (implemented as a sequentially consistent exchange).
func (fb *FunctionBuilder) VolatileStore(val, addr Value) {
	if val.t.IsFloat() {
		it := I32
		if val.t == F64 {
			it = I64
		}
		val = fb.Bitcast(it, val)
	}
	fb.AtomicStore(val, addr, SeqCst)
}
