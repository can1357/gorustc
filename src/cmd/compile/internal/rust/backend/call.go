package backend

import (
	"sort"

	rbase "cmd/compile/internal/rust/base"

	"cmd/compile/internal/ssa"
	"cmd/compile/internal/types"
)

// This file implements calls and block terminators.

// Call calls the function symbol callee with args and returns its results.
// args follow the callee's signature: one Value per Scalar, two per Pair,
// and for a Memory parameter a pointer to the bytes to pass by value. For
// variadic C functions, further scalar arguments may follow.
func (fb *FunctionBuilder) Call(callee *Symbol, args ...Value) []Value {
	if callee.m != fb.m || callee.kind != symFunc {
		bugf("Call: %s is not a function of this module", callee.name)
	}
	return fb.call(callee.sig, callee, Value{}, args, false)
}

// CallIndirect calls the function at address fnPtr, which has signature sig.
func (fb *FunctionBuilder) CallIndirect(sig *Signature, fnPtr Value, args ...Value) []Value {
	if fnPtr.t != Ptr && fnPtr.t != I64 {
		bugf("CallIndirect: callee of type %v", fnPtr.t)
	}
	return fb.call(sig, nil, fnPtr, args, false)
}

// TailCall ends the current block with a guaranteed tail call of callee
// (Rust's `become`): the current frame is released and callee returns
// directly to this function's caller. Both this function and callee must
// have the RustCall convention and the same results, and callee's stack
// arguments must fit in this function's incoming argument area (they do
// when the signatures match, as `become` requires).
func (fb *FunctionBuilder) TailCall(callee *Symbol, args ...Value) {
	if callee.m != fb.m || callee.kind != symFunc {
		bugf("TailCall: %s is not a function of this module", callee.name)
	}
	fb.call(callee.sig, callee, Value{}, args, true)
}

// TailCallIndirect is TailCall of the function at address fnPtr, which has
// signature sig.
func (fb *FunctionBuilder) TailCallIndirect(sig *Signature, fnPtr Value, args ...Value) {
	if fnPtr.t != Ptr && fnPtr.t != I64 {
		bugf("TailCallIndirect: callee of type %v", fnPtr.t)
	}
	fb.call(sig, nil, fnPtr, args, true)
}

// checkTailCall checks that a tail call with signature sig and ABI info ci
// can replace the current frame.
func (fb *FunctionBuilder) checkTailCall(sig *Signature, ci *callABIInfo) {
	if fb.sig.Conv != RustCall || sig.Conv != RustCall {
		bugf("%s: tail call from a %v function to a %v function; only RustCall to RustCall is supported", fb.sym.name, fb.sig.Conv, sig.Conv)
	}
	if sig.Variadic {
		bugf("%s: tail call of a variadic function", fb.sym.name)
	}
	if len(sig.Results) != len(fb.sig.Results) {
		bugf("%s: tail call of %v, whose results differ from the caller's", fb.sym.name, sig)
	}
	for i, t := range sig.Results {
		if t != fb.sig.Results[i] {
			bugf("%s: tail call of %v, whose results differ from the caller's", fb.sym.name, sig)
		}
	}
	if len(ci.blobs) > 0 {
		rbase.Unsupportedf(rbase.Span{}, "backend: %s: tail call passing memory arguments by value", fb.sym.name)
	}
	if ci.info.ArgWidth() > fb.own.info.ArgWidth() {
		bugf("%s: tail call of %v needs %d bytes of arguments, the caller received %d", fb.sym.name, sig, ci.info.ArgWidth(), fb.own.info.ArgWidth())
	}
}

// call calls callee or fnPtr; if tail, as a tail call ending the block.
func (fb *FunctionBuilder) call(sig *Signature, callee *Symbol, fnPtr Value, args []Value, tail bool) []Value {
	nfixed := sig.numParamValues()
	if len(args) < nfixed || len(args) > nfixed && !sig.Variadic {
		bugf("call of %v with %d arguments", sig, len(args))
	}
	var extra []Type
	for _, a := range args[nfixed:] {
		extra = append(extra, a.t)
	}
	ci := sig.callInfo(extra)
	in := ci.info.InParams()
	if tail {
		fb.checkTailCall(sig, ci)
	}

	// By-value memory arguments are copied into the outgoing argument area
	// right before the call.
	for _, bl := range ci.blobs {
		src := args[bl.value]
		if src.t != Ptr && src.t != I64 {
			bugf("call of %v: memory argument %d is a %v, want a pointer", sig, bl.value, src.t)
		}
		dst := fb.blk().NewValue1I(fb.pos, ssa.OpOffPtr, goTypes[Ptr], bl.off, fb.sp)
		fb.move(Value{dst, Ptr}, src, bl.size)
	}

	ssaArgs := make([]*ssa.Value, 0, len(in)+2)
	if callee == nil {
		ssaArgs = append(ssaArgs, fnPtr.v)
	}
	for i, a := range args {
		pk := ci.pieces[i]
		if pk < 0 {
			continue
		}
		want := in[pk].Type
		if !a.IsValid() {
			bugf("call of %v: argument %d is invalid", sig, i)
		}
		x := a.v
		if a.t.IsInt() {
			x = fb.asInt(a)
		}
		if x.Type.Size() != want.Size() || x.Type.IsFloat() != want.IsFloat() {
			bugf("call of %v: argument %d has type %v", sig, i, a.t)
		}
		if x.Type != want {
			x = fb.v1(ssa.OpCopy, want, x)
		}
		ssaArgs = append(ssaArgs, x)
	}
	if ci.hiddenAL {
		ssaArgs = append(ssaArgs, fb.constInt(I64, int64(ci.vecRegs)))
	}
	ssaArgs = append(ssaArgs, fb.mem())

	var aux *ssa.AuxCall
	op := ssa.OpInterLECall
	if callee != nil {
		aux = ssa.StaticAuxCall(callee.lsym, ci.info)
		op = ssa.OpStaticLECall
	} else {
		aux = ssa.InterfaceAuxCall(ci.info)
	}
	if tail {
		op = map[ssa.Op]ssa.Op{ssa.OpStaticLECall: ssa.OpTailLECall, ssa.OpInterLECall: ssa.OpTailInterLECall}[op]
	}
	c := fb.blk().NewValue0A(fb.pos, op, aux.LateExpansionResultType(), aux)
	c.AddArgs(ssaArgs...)
	c.AuxInt = ci.info.ArgWidth()
	if tail {
		mem := fb.blk().NewValue1I(fb.pos, ssa.OpSelectN, types.TypeMem, int64(len(sig.Results)), c)
		b := fb.terminate()
		b.Kind = ssa.BlockRetJmp
		b.SetControl(mem)
		return nil
	}
	fb.lastCall = c
	fb.setMem(fb.blk().NewValue1I(fb.pos, ssa.OpSelectN, types.TypeMem, int64(len(sig.Results)), c))
	res := make([]Value, len(sig.Results))
	for i, t := range sig.Results {
		res[i] = Value{fb.blk().NewValue1I(fb.pos, ssa.OpSelectN, goTypes[t], int64(i), c), t}
	}
	return res
}

// terminate marks the current block terminated and returns its SSA block.
func (fb *FunctionBuilder) terminate() *ssa.Block {
	b := fb.blk()
	b.Pos = fb.pos
	fb.cur.terminated = true
	return b
}

func (fb *FunctionBuilder) checkTarget(b *Block) {
	if b == nil || b.fb != fb {
		bugf("branch to a block of another function")
	}
	if b == fb.userEntry {
		// The entry block may be a branch target: the hidden Go entry block
		// precedes it.
		return
	}
}

// Jump ends the current block with an unconditional jump to target.
func (fb *FunctionBuilder) Jump(target *Block) {
	fb.checkTarget(target)
	b := fb.terminate()
	b.Kind = ssa.BlockPlain
	b.AddEdgeTo(target.start)
}

// Brif ends the current block with a branch to then if cond is non-zero,
// else to els.
func (fb *FunctionBuilder) Brif(cond Value, then, els *Block) {
	fb.checkTarget(then)
	fb.checkTarget(els)
	if then == els {
		fb.Jump(then)
		return
	}
	c := fb.asBool(cond)
	b := fb.terminate()
	b.Kind = ssa.BlockIf
	b.SetControl(c)
	b.AddEdgeTo(then.start)
	b.AddEdgeTo(els.start)
}

// Return ends the current block by returning vals, which must match the
// signature's results.
func (fb *FunctionBuilder) Return(vals ...Value) {
	if len(vals) != len(fb.sig.Results) {
		bugf("%s: returning %d values, signature has %d results", fb.sym.name, len(vals), len(fb.sig.Results))
	}
	args := make([]*ssa.Value, 0, len(vals)+len(fb.hidden)+1)
	for i, v := range vals {
		t := fb.sig.Results[i]
		if !compatible(t, v.t) {
			bugf("%s: result %d has type %v, want %v", fb.sym.name, i, v.t, t)
		}
		args = append(args, fb.canon(v, t))
	}
	args = append(args, fb.hidden...)
	args = append(args, fb.mem())
	m := fb.blk().NewValue0(fb.pos, ssa.OpMakeResult, fb.f.OwnAux.LateExpansionResultType())
	m.AddArgs(args...)
	b := fb.terminate()
	b.Kind = ssa.BlockRet
	b.SetControl(m)
}

// Trap ends the current block with an illegal-instruction trap (ud2).
func (fb *FunctionBuilder) Trap() {
	t := fb.v1(ssa.OpTrap, types.TypeMem, fb.mem())
	b := fb.terminate()
	b.Kind = ssa.BlockExit
	b.SetControl(t)
}

// Unreachable ends the current block, which is never executed. It is
// compiled as a trap.
func (fb *FunctionBuilder) Unreachable() { fb.Trap() }

// Invoke ends the current block with a call that continues at normal when
// the callee returns and at unwind, a landing pad, when an exception
// unwinds through it. It returns the call's results, which may only be used
// on the normal path. In a landing pad, ExceptionPointer returns the
// exception object; a cleanup pad typically ends by calling _Unwind_Resume
// with it. Functions containing invokes need a personality routine (see
// SetPersonality).
func (fb *FunctionBuilder) Invoke(callee *Symbol, args []Value, normal, unwind *Block) []Value {
	if callee.m != fb.m || callee.kind != symFunc {
		bugf("Invoke: %s is not a function of this module", callee.name)
	}
	return fb.invoke(callee.sig, callee, Value{}, args, normal, unwind)
}

// InvokeIndirect is Invoke through a function pointer of signature sig.
func (fb *FunctionBuilder) InvokeIndirect(sig *Signature, fnPtr Value, args []Value, normal, unwind *Block) []Value {
	if fnPtr.t != Ptr && fnPtr.t != I64 {
		bugf("InvokeIndirect: callee of type %v", fnPtr.t)
	}
	return fb.invoke(sig, nil, fnPtr, args, normal, unwind)
}

func (fb *FunctionBuilder) invoke(sig *Signature, callee *Symbol, fnPtr Value, args []Value, normal, unwind *Block) []Value {
	fb.checkTarget(normal)
	fb.checkTarget(unwind)
	res := fb.call(sig, callee, fnPtr, args, false)
	fb.endInvoke(normal, unwind)
	return res
}

// endInvoke ends the current block, whose last instruction is the call
// fb.lastCall, as an invoke continuing at normal or unwinding to unwind.
func (fb *FunctionBuilder) endInvoke(normal, unwind *Block) {
	c := fb.lastCall
	// The block ends with the call: a Defer block jumps to its first
	// successor and keeps the second (the landing pad entry) alive; the
	// call is scheduled last in the block.
	b := fb.terminate()
	b.Kind = ssa.BlockDefer
	b.SetControl(fb.getDef(b, memVar))
	b.AddEdgeTo(normal.start)
	pad := fb.newInternalBlock(ssa.BlockPlain)
	b.AddEdgeTo(pad)
	b.Likely = ssa.BranchLikely
	// The landing pad entry receives the exception pointer and continues
	// in the frontend's unwind block.
	lp := pad.NewValue1(fb.pos, ssa.OpLandingPad, goTypes[Ptr], fb.use(pad, memVar))
	if fb.excVar == 0 {
		fb.excVar = fb.DeclareVar(Ptr)
	}
	fb.setDef(pad, fb.excVar, lp)
	pad.AddEdgeTo(unwind.start)
	fb.invokes = append(fb.invokes, invokeRec{call: c, unwind: unwind})
}

// ExceptionPointer returns, in a landing pad (a block reached through the
// unwind edge of Invoke), the exception object delivered by the unwinder.
func (fb *FunctionBuilder) ExceptionPointer() Value {
	if fb.excVar == 0 {
		bugf("%s: ExceptionPointer without any Invoke", fb.sym.name)
	}
	return fb.Use(fb.excVar)
}

// SetCatchAll makes the landing pad b catch every exception (a catch-all
// clause, as used by Rust's catch_unwind) instead of being a cleanup that
// runs while unwinding continues.
func (fb *FunctionBuilder) SetCatchAll(b *Block) {
	fb.checkTarget(b)
	if fb.catchAll == nil {
		fb.catchAll = make(map[*Block]bool)
	}
	fb.catchAll[b] = true
}

// SetPersonality selects the personality routine (for example
// rust_eh_personality) the unwinder consults for this function's landing
// pads. It defaults to Options.Personality.
func (fb *FunctionBuilder) SetPersonality(sym *Symbol) {
	if sym.m != fb.m || sym.kind != symFunc {
		bugf("SetPersonality: %s is not a function of this module", sym.name)
	}
	fb.personality = sym
}

// SwitchCase is one arm of a Switch.
type SwitchCase struct {
	Value  uint64 // compared with the low bits of the switched value
	Target *Block
}

// Switch ends the current block with a multi-way branch on the integer v:
// to the target of the case equal to v, or to def. Dense case ranges are
// compiled to jump tables, sparse ones to a binary search.
func (fb *FunctionBuilder) Switch(v Value, cases []SwitchCase, def *Block) {
	fb.checkInt("Switch", v)
	fb.checkTarget(def)
	t := v.t
	if t == Ptr {
		t = I64
	}
	mask := ^uint64(0)
	if t.Bits() < 64 {
		mask = 1<<t.Bits() - 1
	}
	cs := make([]SwitchCase, 0, len(cases))
	seen := make(map[uint64]bool, len(cases))
	for _, c := range cases {
		fb.checkTarget(c.Target)
		c.Value &= mask
		if !seen[c.Value] { // the first arm for a value wins
			seen[c.Value] = true
			cs = append(cs, c)
		}
	}
	sort.Slice(cs, func(i, j int) bool { return cs[i].Value < cs[j].Value })
	x := fb.toWidth(fb.asInt(v), v.t, I64, false)
	fb.terminate()
	cur := fb.cur.cur
	fb.switchTree(cur, x, clusterCases(cs), def)
}

// switchCluster is a run of sorted cases: one value, or a dense range
// compiled to a jump table.
type switchCluster struct {
	cases []SwitchCase
	table bool
}

func (c switchCluster) lo() uint64 { return c.cases[0].Value }
func (c switchCluster) hi() uint64 { return c.cases[len(c.cases)-1].Value }

// Jump tables need at least minTableCases cases filling at least
// 1/maxTableSparsity of their range.
const (
	minTableCases    = 4
	maxTableSparsity = 3
	maxTableSize     = 1 << 16
)

func clusterCases(cs []SwitchCase) []switchCluster {
	var out []switchCluster
	for i := 0; i < len(cs); {
		j := i + 1
		for j < len(cs) {
			span := cs[j].Value - cs[i].Value
			if span >= maxTableSize || span+1 > uint64(maxTableSparsity*(j-i+1)) {
				break
			}
			j++
		}
		if j-i >= minTableCases {
			out = append(out, switchCluster{cases: cs[i:j], table: true})
			i = j
			continue
		}
		out = append(out, switchCluster{cases: cs[i : i+1]})
		i++
	}
	return out
}

// switchTree emits a binary search over clusters into block b, which has
// no successors yet; x is the switched value zero-extended to 64 bits.
func (fb *FunctionBuilder) switchTree(b *ssa.Block, x *ssa.Value, cl []switchCluster, def *Block) {
	u64 := goTypes[I64]
	k := func(blk *ssa.Block, c uint64) *ssa.Value { return fb.f.ConstInt64(u64, int64(c)) }
	switch {
	case len(cl) == 0:
		b.Kind = ssa.BlockPlain
		b.AddEdgeTo(def.start)
	case len(cl) == 1 && !cl[0].table:
		c := cl[0].cases[0]
		cond := b.NewValue2(fb.pos, ssa.OpEq64, tBool, x, k(b, c.Value))
		b.Kind = ssa.BlockIf
		b.SetControl(cond)
		b.AddEdgeTo(c.Target.start)
		b.AddEdgeTo(def.start)
	case len(cl) == 1:
		c := cl[0]
		lo, hi := c.lo(), c.hi()
		idx := x
		if lo != 0 {
			idx = b.NewValue2(fb.pos, ssa.OpSub64, u64, x, k(b, lo))
		}
		inRange := b.NewValue2(fb.pos, ssa.OpLeq64U, tBool, idx, k(b, hi-lo))
		jt := fb.newInternalBlock(ssa.BlockJumpTable)
		b.Kind = ssa.BlockIf
		b.SetControl(inRange)
		b.AddEdgeTo(jt)
		b.AddEdgeTo(def.start)
		b.Likely = ssa.BranchLikely
		jt.SetControl(jt.NewValue1(fb.pos, ssa.OpCopy, types.Types[types.TUINTPTR], idx))
		next := 0
		for v := lo; ; v++ {
			if next < len(c.cases) && c.cases[next].Value == v {
				jt.AddEdgeTo(c.cases[next].Target.start)
				next++
			} else {
				jt.AddEdgeTo(def.start)
			}
			if v == hi {
				break
			}
		}
	default:
		mid := len(cl) / 2
		left := fb.newInternalBlock(ssa.BlockPlain)
		right := fb.newInternalBlock(ssa.BlockPlain)
		cond := b.NewValue2(fb.pos, ssa.OpLess64U, tBool, x, k(b, cl[mid].lo()))
		b.Kind = ssa.BlockIf
		b.SetControl(cond)
		b.AddEdgeTo(left)
		b.AddEdgeTo(right)
		fb.switchTree(left, x, cl[:mid], def)
		fb.switchTree(right, x, cl[mid:], def)
	}
}
