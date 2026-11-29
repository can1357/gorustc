package backend

import (
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"slices"
	"strings"

	"cmd/compile/internal/abi"
	"cmd/compile/internal/ir"
	rbase "cmd/compile/internal/rust/base"
	"cmd/compile/internal/ssa"
	"cmd/compile/internal/ssagen"
	"cmd/compile/internal/types"
	"cmd/internal/src"
)

// Value is an SSA value of a scalar Type, produced by a FunctionBuilder and
// valid only within it. The zero Value is invalid.
type Value struct {
	v *ssa.Value
	t Type
}

// Type returns the scalar type of v.
func (v Value) Type() Type { return v.t }

// IsValid reports whether v is a real value (not the zero Value).
func (v Value) IsValid() bool { return v.v != nil }

// Variable is a mutable variable of a FunctionBuilder (see DeclareVar). The
// builder constructs SSA form (phis) for variables automatically.
type Variable int32

// memVar is the internal variable holding the memory state.
const memVar Variable = 0

// Block is a basic block under construction. Instructions are appended to
// the block selected with FunctionBuilder.SwitchToBlock; each block must
// end with exactly one terminator (Jump, Brif, Switch, Return, Trap,
// Unreachable or Invoke).
type Block struct {
	fb         *FunctionBuilder
	start      *ssa.Block // jump target
	cur        *ssa.Block // block currently receiving instructions
	terminated bool
	id         int
}

// String returns a name for b for diagnostics.
func (b *Block) String() string { return fmt.Sprintf("block%d", b.id) }

// FunctionBuilder builds the body of one function. It is not safe for
// concurrent use, but any number of builders (of distinct functions) may
// run concurrently on different goroutines.
type FunctionBuilder struct {
	m   *Module
	sym *Symbol
	sig *Signature
	fn  *ir.Func
	f   *ssa.Func
	st  *fbState // recycled scratch state; nil after Finish

	entry            *ssa.Block // hidden Go entry block, jumps to userEntry
	userEntry        *Block
	startmem, sp, sb *ssa.Value
	own              *callABIInfo
	params           []Value
	hidden           []*ssa.Value // incoming callee-saved registers (CCall)

	blocks []*Block
	cur    *Block

	varTypes []Type // by Variable; varTypes[memVar] unused
	fwdRefs  []fwdRef

	slots    int
	finished bool

	// pos is the position given to new values and blocks; its line is an
	// index into locs (see SetSrcLoc).
	pos  src.XPos
	locs []SrcLoc

	va *vaInfo // variable arguments, for variadic C functions

	// Exception handling (see Invoke).
	lastCall    *ssa.Value
	invokes     []invokeRec
	excVar      Variable
	catchAll    map[*Block]bool
	personality *Symbol
}

type invokeRec struct {
	call   *ssa.Value // the call ending the invoke's Defer block
	unwind *Block
}

type fwdRef struct {
	v    *ssa.Value
	b    *ssa.Block
	var_ Variable
}

// NewFunction starts the definition of the function symbol sym, which must
// have been declared with DeclareFunc in this module and not yet defined.
// The returned builder is positioned at the function's entry block, whose
// parameters are available through Params.
func (m *Module) NewFunction(sym *Symbol) *FunctionBuilder {
	initGo()
	if sym.m != m || sym.kind != symFunc {
		bugf("NewFunction: %s is not a function of this module", sym.name)
	}
	if !sym.defined.CompareAndSwap(false, true) {
		bugf("NewFunction: %s defined twice", sym.name)
	}
	sig := sym.sig
	st := getState()
	fb := &FunctionBuilder{m: m, sym: sym, sig: sig, st: st, pos: noLocPos,
		varTypes: append(st.varTypes[:0], InvalidType), fwdRefs: st.fwdRefs[:0], blocks: st.blocks[:0]}

	gsym := &types.Sym{Name: sym.name, Pkg: types.LocalPkg}
	fn := ir.NewFunc(fb.pos, fb.pos, gsym, emptyFnType)
	fn.LSym = sym.lsym
	fn.ABI = sig.Conv.objABI()
	fn.Dcl = make([]*ir.Name, 0, sig.numParamValues()+len(sig.Results)+4)
	fn.DebugInfo = &ssa.FuncDebug{}
	sym.lsym.NewFuncInfo()
	fb.fn = fn

	conf := ssaConf
	if m.opts.OptimizeSSA {
		conf = optConfig()
	}
	f := conf.NewFunc(ssagen.NewForeignFrontend(fn), &st.cache)
	fb.f = f
	f.Name = sym.name
	f.Type = emptyFnType
	f.NoSplit = true
	f.ABI0 = ssaConf.ABI0
	f.ABI1 = ssaConf.ABI1
	f.ABIDefault = ssaConf.ABI1
	f.Entry = f.NewBlock(ssa.BlockPlain)
	f.Entry.Pos = fb.pos
	fb.entry = f.Entry
	fb.startmem = f.Entry.NewValue0(fb.pos, ssa.OpInitMem, types.TypeMem)
	fb.sp = f.Entry.NewValue0(fb.pos, ssa.OpSP, types.Types[types.TUINTPTR])
	fb.sb = f.Entry.NewValue0(fb.pos, ssa.OpSB, types.Types[types.TUINTPTR])
	fb.setDef(f.Entry, memVar, fb.startmem)

	fb.setupParams()

	fb.userEntry = fb.CreateBlock()
	fb.entry.AddEdgeTo(fb.userEntry.start)
	fb.SwitchToBlock(fb.userEntry)
	return fb
}

// setupParams creates the incoming parameter values and the function's own
// ABI description.
func (fb *FunctionBuilder) setupParams() {
	sig, fn, f := fb.sig, fb.fn, fb.f
	own := sig.ownInfo()
	fb.own = own
	info := own.info
	in := info.InParams()
	argVals := make(map[int]*ssa.Value) // by in-assignment index
	vi := 0
	for _, p := range sig.Params {
		switch p.Kind {
		case ParamScalar, ParamPair:
			ts := []Type{p.T}
			if p.Kind == ParamPair {
				ts = append(ts, p.T2)
			}
			for _, t := range ts {
				a := &in[own.pieces[vi]]
				n := paramName(fn, ir.PPARAM, vi, a.Type)
				a.Name = n
				n.SetFrameOffset(paramFrameOffset(a, info))
				var v *ssa.Value
				if len(a.Registers) == 0 && sig.Conv == RustCall {
					// Load stack parameters right away rather than leave
					// OpArgs the register allocator may reload from the
					// argument area at any time: a tail call overwrites
					// that area with the callee's arguments.
					n.SetAddrtaken(true)
					addr := fb.entry.NewValue2A(fb.pos, ssa.OpLocalAddr, goTypes[Ptr], n, fb.sp, fb.startmem)
					v = fb.entry.NewValue2(fb.pos, ssa.OpLoad, a.Type, addr, fb.startmem)
				} else {
					v = fb.entry.NewValue0A(fb.pos, ssa.OpArg, a.Type, n)
				}
				argVals[own.pieces[vi]] = v
				fb.params = append(fb.params, Value{v, t})
				vi++
			}
		case ParamMemory:
			var blob blobArg
			for _, bl := range own.blobs {
				if bl.value == vi {
					blob = bl
				}
			}
			n := paramName(fn, ir.PPARAM, vi, memBlock(types.RoundUp(p.Size, 8), min(p.Align, 16)))
			n.SetFrameOffset(blob.off)
			n.SetAddrtaken(true)
			v := fb.entry.NewValue2A(fb.pos, ssa.OpLocalAddr, goTypes[Ptr], n, fb.sp, fb.startmem)
			fb.params = append(fb.params, Value{v, Ptr})
			vi++
		}
	}
	for i := len(in) - len(calleeSavedAllocatable); sig.Conv == CCall && i < len(in); i++ {
		a := &in[i]
		n := paramName(fn, ir.PPARAM, i+1000, a.Type)
		a.Name = n
		fb.hidden = append(fb.hidden, fb.entry.NewValue0A(fb.pos, ssa.OpArg, a.Type, n))
	}
	if sig.Variadic {
		fb.setupVarArgs(own, in, argVals)
	}
	out := info.OutParams()
	for i := range out {
		a := &out[i]
		n := paramName(fn, ir.PPARAMOUT, i, a.Type)
		a.Name = n
		if len(a.Registers) > 0 {
			n.SetIsOutputParamInRegisters(true)
		} else {
			n.SetFrameOffset(paramFrameOffset(a, info))
		}
	}
	f.OwnAux = ssa.OwnAuxCall(fb.sym.lsym, info)
	f.ABISelf = info.Config()
}

// SysV register save area of variadic functions (§3.5.7): rdi..r9 at
// 0..48, xmm0..xmm7 at 48..176 (16 bytes each).
const (
	regSaveAreaSize = 176
	regSaveFPBase   = 48
)

// setupVarArgs spills every argument register into the register save area
// of a variadic function and computes the address of its first variadic
// stack argument, for VaStart.
func (fb *FunctionBuilder) setupVarArgs(own *callABIInfo, in []abi.ABIParamAssignment, argVals map[int]*ssa.Value) {
	e := fb.entry
	slot := fb.CreateStackSlot(regSaveAreaSize, 16)
	save := e.NewValue2A(fb.pos, ssa.OpLocalAddr, goTypes[Ptr], slot.n, fb.sp, fb.startmem)
	mem := fb.startmem
	for i, k := range own.argRegParams {
		v := argVals[k]
		if v == nil {
			a := &in[k]
			n := paramName(fb.fn, ir.PPARAM, 2000+i, a.Type)
			a.Name = n
			v = e.NewValue0A(fb.pos, ssa.OpArg, a.Type, n)
		}
		off := int64(8 * i)
		if i >= cNumIntArgRegs {
			off = regSaveFPBase + 16*int64(i-cNumIntArgRegs)
		}
		p := e.NewValue1I(fb.pos, ssa.OpOffPtr, goTypes[Ptr], off, save)
		mem = e.NewValue3A(fb.pos, ssa.OpStore, types.TypeMem, v.Type, p, v, mem)
	}
	fb.setDef(e, memVar, mem)
	// The variadic stack arguments follow the named ones in the caller's
	// outgoing argument area.
	n := paramName(fb.fn, ir.PPARAM, 3000, memBlock(8, 8))
	n.SetFrameOffset(own.namedStack)
	n.SetAddrtaken(true)
	fb.va = &vaInfo{
		regSave:  save,
		overflow: e.NewValue2A(fb.pos, ssa.OpLocalAddr, goTypes[Ptr], n, fb.sp, fb.startmem),
		gpOffset: int64(8 * own.namedInt),
		fpOffset: regSaveFPBase + int64(16*own.namedFloat),
	}
}

// vaInfo describes the variable arguments of a variadic function.
type vaInfo struct {
	regSave, overflow  *ssa.Value // addresses, computed in the entry block
	gpOffset, fpOffset int64
}

// VaStart initializes the SysV va_list (struct __va_list_tag, 24 bytes,
// 8-aligned) at ap for the variable arguments of the variadic C function
// being built: gp_offset (i32) at 0, fp_offset (i32) at 4,
// overflow_arg_area (ptr) at 8 and reg_save_area (ptr) at 16. Integer
// arguments are read from reg_save_area+gp_offset while gp_offset < 48,
// SSE arguments from reg_save_area+fp_offset while fp_offset < 176 (each
// slot 16 bytes, of which the low 8 hold the double), all others from
// overflow_arg_area in 8-byte steps (rustc's emit_x86_64_sysv64_va_arg).
// Only the low 8 bytes of each XMM register are saved: __m128 and long
// double variadic arguments are not supported.
func (fb *FunctionBuilder) VaStart(ap Value) {
	if fb.va == nil {
		bugf("VaStart in %s, which is not a variadic function", fb.sym.name)
	}
	fb.Store(fb.Iconst(I32, fb.va.gpOffset), ap, 0)
	fb.Store(fb.Iconst(I32, fb.va.fpOffset), ap, 4)
	fb.Store(Value{fb.va.overflow, Ptr}, ap, 8)
	fb.Store(Value{fb.va.regSave, Ptr}, ap, 16)
}

// paramFrameOffset returns the frame offset of an incoming parameter or
// result (its stack slot, or the ABI spill slot of a register parameter).
func paramFrameOffset(a *abi.ABIParamAssignment, info *abi.ABIParamResultInfo) int64 {
	if len(a.Registers) > 0 && info.Config().RegMap() != nil {
		return 0 // foreign conventions have no spill slots
	}
	return a.FrameOffset(info)
}

// Params returns the function's parameter values in signature order; a
// Pair parameter contributes two values, a Memory parameter one pointer to
// its incoming copy.
func (fb *FunctionBuilder) Params() []Value { return fb.params }

// Signature returns the signature of the function being built.
func (fb *FunctionBuilder) Signature() *Signature { return fb.sig }

// EntryBlock returns the function's entry block.
func (fb *FunctionBuilder) EntryBlock() *Block { return fb.userEntry }

// CreateBlock creates a new, empty block.
func (fb *FunctionBuilder) CreateBlock() *Block {
	b := fb.f.NewBlock(ssa.BlockPlain)
	b.Pos = fb.pos
	blk := fb.st.newBlock()
	blk.fb, blk.start, blk.cur, blk.id = fb, b, b, len(fb.blocks)
	fb.blocks = append(fb.blocks, blk)
	return blk
}

// SwitchToBlock directs subsequent instructions to b, which must not be
// terminated yet.
func (fb *FunctionBuilder) SwitchToBlock(b *Block) {
	if b.fb != fb {
		bugf("SwitchToBlock: block of another function")
	}
	if b.terminated {
		bugf("SwitchToBlock: %v of %s is already terminated", b, fb.sym.name)
	}
	fb.cur = b
}

// CurrentBlock returns the block receiving instructions.
func (fb *FunctionBuilder) CurrentBlock() *Block { return fb.cur }

// IsTerminated reports whether b already has its terminator.
func (b *Block) IsTerminated() bool { return b.terminated }

// blk returns the SSA block receiving instructions, checking that the
// current block is open.
func (fb *FunctionBuilder) blk() *ssa.Block {
	if fb.cur == nil || fb.cur.terminated {
		bugf("%s: instruction emitted without an open block", fb.sym.name)
	}
	return fb.cur.cur
}

// newInternalBlock creates a block used inside the lowering of one
// instruction (loops, diamonds).
func (fb *FunctionBuilder) newInternalBlock(kind ssa.BlockKind) *ssa.Block {
	b := fb.f.NewBlock(kind)
	b.Pos = fb.pos
	return b
}

// setCur continues the current Block's instruction stream in b.
func (fb *FunctionBuilder) setCur(b *ssa.Block) { fb.cur.cur = b }

// DeclareVar declares a new mutable variable of type t.
func (fb *FunctionBuilder) DeclareVar(t Type) Variable {
	if t == InvalidType || t >= numTypes {
		bugf("DeclareVar: invalid type")
	}
	fb.varTypes = append(fb.varTypes, t)
	return Variable(len(fb.varTypes) - 1)
}

// Def assigns val to variable v at the current position.
func (fb *FunctionBuilder) Def(v Variable, val Value) {
	if v <= memVar || int(v) >= len(fb.varTypes) {
		bugf("Def: unknown variable %d", v)
	}
	t := fb.varTypes[v]
	if !compatible(t, val.t) {
		bugf("Def: variable %d of type %v assigned a %v", v, t, val.t)
	}
	fb.setDef(fb.blk(), v, fb.canon(val, t))
}

// Use returns the current value of variable v. A variable read before any
// assignment on some path has value zero on that path.
func (fb *FunctionBuilder) Use(v Variable) Value {
	if v <= memVar || int(v) >= len(fb.varTypes) {
		bugf("Use: unknown variable %d", v)
	}
	return Value{fb.use(fb.blk(), v), fb.varTypes[v]}
}

// compatible reports whether a value of type have may be stored in a
// variable of type want (Ptr and I64 interconvert implicitly).
func compatible(want, have Type) bool {
	return want == have || want == Ptr && have == I64 || want == I64 && have == Ptr
}

// canon returns the SSA value of v in the canonical Go type of t, so that
// phis of a variable have uniformly typed arguments.
func (fb *FunctionBuilder) canon(v Value, t Type) *ssa.Value {
	if v.v.Type.IsBoolean() {
		return fb.asInt(v)
	}
	if v.t != t {
		return fb.blk().NewValue1(fb.pos, ssa.OpCopy, goTypes[t], v.v)
	}
	return v.v
}

func (fb *FunctionBuilder) varGoType(v Variable) *types.Type {
	if v == memVar {
		return types.TypeMem
	}
	return goTypes[fb.varTypes[v]]
}

func (fb *FunctionBuilder) setDef(b *ssa.Block, v Variable, val *ssa.Value) {
	fb.st.defs.set(b, v, val)
}

func (fb *FunctionBuilder) getDef(b *ssa.Block, v Variable) *ssa.Value {
	return fb.st.defs.get(b, v)
}

// use returns the value of v in block b at the current end of b,
// inserting a forward reference if b has no definition yet.
func (fb *FunctionBuilder) use(b *ssa.Block, v Variable) *ssa.Value {
	if d := fb.getDef(b, v); d != nil {
		return d
	}
	r := b.NewValue0(fb.pos, ssa.OpFwdRef, fb.varGoType(v))
	fb.fwdRefs = append(fb.fwdRefs, fwdRef{r, b, v})
	fb.setDef(b, v, r)
	return r
}

func (fb *FunctionBuilder) mem() *ssa.Value     { return fb.use(fb.blk(), memVar) }
func (fb *FunctionBuilder) setMem(m *ssa.Value) { fb.setDef(fb.blk(), memVar, m) }

// resolveVars replaces all forward references by the reaching definitions,
// creating phis at merge points.
func (fb *FunctionBuilder) resolveVars() {
	f, st := fb.f, fb.st
	reachable := st.reachable[:0]
	if n := f.NumBlocks(); cap(reachable) < n {
		reachable = make([]bool, n)
	} else {
		reachable = reachable[:n]
		clear(reachable)
	}
	st.reachable = reachable
	stack := append(st.stack[:0], f.Entry)
	reachable[f.Entry.ID] = true
	for len(stack) > 0 {
		b := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, e := range b.Succs {
			if c := e.Block(); !reachable[c.ID] {
				reachable[c.ID] = true
				stack = append(stack, c)
			}
		}
	}
	st.stack = stack[:0]
	st.startVals.reset()
	for i := 0; i < len(fb.fwdRefs); i++ { // resolution may append
		r := fb.fwdRefs[i]
		var val *ssa.Value
		if reachable[r.b.ID] {
			val = fb.startVal(r.b, r.var_)
		} else {
			val = fb.zeroOf(r.var_)
		}
		r.v.Op = ssa.OpCopy
		r.v.SetArgs1(val)
	}
}

// outgoingVal returns the value of v at the end of block b.
func (fb *FunctionBuilder) outgoingVal(b *ssa.Block, v Variable) *ssa.Value {
	if !fb.st.reachable[b.ID] {
		return fb.zeroOf(v)
	}
	if d := fb.getDef(b, v); d != nil {
		return d
	}
	return fb.startVal(b, v)
}

// startVal returns the value of v on entry to block b.
func (fb *FunctionBuilder) startVal(b *ssa.Block, v Variable) *ssa.Value {
	if sv := fb.st.startVals.get(b, v); sv != nil {
		return sv
	}
	var val *ssa.Value
	switch len(b.Preds) {
	case 0:
		val = fb.zeroOf(v)
		fb.setStartVal(b, v, val)
	case 1:
		// Chains of single-predecessor blocks end at the entry, at a
		// merge point or at a definition: a cycle of them would be
		// unreachable, and outgoingVal does not look into unreachable
		// blocks.
		p := b.Preds[0].Block()
		val = fb.outgoingVal(p, v)
		fb.setStartVal(b, v, val)
	default:
		phi := b.NewValue0(fb.pos, ssa.OpPhi, fb.varGoType(v))
		fb.setStartVal(b, v, phi)
		for _, e := range b.Preds {
			phi.AddArg(fb.outgoingVal(e.Block(), v))
		}
		val = phi
	}
	return val
}

func (fb *FunctionBuilder) setStartVal(b *ssa.Block, v Variable, val *ssa.Value) {
	fb.st.startVals.set(b, v, val)
}

// zeroOf returns the value of an undefined variable: zero, or the initial
// memory state.
func (fb *FunctionBuilder) zeroOf(v Variable) *ssa.Value {
	if v == memVar {
		return fb.startmem
	}
	return fb.zeroValue(fb.varTypes[v])
}

func (fb *FunctionBuilder) zeroValue(t Type) *ssa.Value {
	switch t {
	case F32:
		return fb.f.ConstFloat32(goTypes[t], 0)
	case F64:
		return fb.f.ConstFloat64(goTypes[t], 0)
	case Ptr:
		return fb.f.ConstNil(goTypes[t])
	}
	return fb.constInt(t, 0)
}

// Finish completes the function: it checks that every reachable block is
// terminated, constructs SSA form, runs the Go SSA pipeline (optimization,
// lowering, register allocation), assembles the machine code and records
// it in the module. The builder must not be used afterwards.
//
// A failure is confined to this function: Finish returns it as an error,
// a *base.ICE for panics (Unsupported ones as raised, others with the Go
// stack of the panic), and leaves the module as if the function had never
// been started (see Abandon). Other functions, finished or concurrently
// built, are unaffected.
func (fb *FunctionBuilder) Finish() (err error) {
	if fb.finished {
		bugf("Finish called twice for %s", fb.sym.name)
	}
	fb.finished = true
	defer func() {
		if r := recover(); r != nil {
			err = panicError(fb.sym.name, r)
		}
		if err != nil {
			fb.discard()
		}
	}()
	return fb.finish()
}

// Abandon gives up a function whose building failed before Finish (for
// example a panic in the frontend while generating its body): its symbol
// stays declared but undefined, as an import, and assembly and data the
// function owns (AppendAsm with its name, SetOwner) are dropped. It does
// nothing after Finish.
func (fb *FunctionBuilder) Abandon() {
	if fb.finished {
		return
	}
	fb.finished = true
	fb.discard()
}

// panicError converts a panic while compiling function name into an error.
func panicError(name string, r any) error {
	if ice, ok := r.(*rbase.ICE); ok {
		if !ice.Unsupported && ice.Stack == nil {
			ice.Stack = debug.Stack()
		}
		return ice
	}
	return &rbase.ICE{Msg: fmt.Sprintf("backend: compiling %s: %v", name, r), Stack: debug.Stack()}
}

// discard drops the function after a failure: its symbol becomes an
// undefined import again, and its scratch state (whose SSA cache may be
// inconsistent) is not reused.
func (fb *FunctionBuilder) discard() {
	m, sym := fb.m, fb.sym
	ls := sym.lsym
	ls.P, ls.R, ls.Extra, ls.Size = nil, nil, nil, 0
	m.mu.Lock()
	delete(m.funcUnits, sym)
	for _, s := range m.order {
		if s.owner == sym && s.kind == symData {
			s.data = nil
			s.defined.Store(false)
		}
	}
	m.mu.Unlock()
	m.asmMu.Lock()
	m.asm = slices.DeleteFunc(m.asm, func(c asmChunk) bool { return c.unit == sym.name })
	m.asmMu.Unlock()
	sym.defined.Store(false)
	fb.st, fb.f, fb.blocks, fb.fwdRefs, fb.varTypes = nil, nil, nil, nil, nil
}

// testFinishHook, if set by a test, runs at the start of compilation.
var testFinishHook func(name string)

func (fb *FunctionBuilder) finish() (err error) {
	if testFinishHook != nil {
		testFinishHook(fb.sym.name)
	}
	for _, b := range fb.blocks {
		if !b.terminated {
			if len(b.start.Preds) > 0 || b == fb.userEntry {
				return fmt.Errorf("%s: %v is not terminated", fb.sym.name, b)
			}
			// An unused, empty block: make it a dead trap.
			fb.cur = b
			fb.Trap()
		}
	}
	fb.resolveVars()

	dump := fb.m.dumpWanted(fb.sym.name)
	var dw io.Writer
	if dump {
		dw = fb.m.dumpWriter()
		fmt.Fprintf(dw, "=== SSA of %s before compilation ===\n%s\n", fb.sym.name, fb.f.String())
	}

	worker := <-workers
	defer func() { workers <- worker }()
	var asm strings.Builder
	var asmw io.Writer
	if dump {
		asmw = &asm
	}
	var invokes []*ssa.AuxCall
	for _, iv := range fb.invokes {
		invokes = append(invokes, iv.call.Aux.(*ssa.AuxCall))
	}
	ranges, err := ssagen.CompileForeign(fb.f, worker, asmw, fb.posString, invokes)
	if err != nil {
		return err
	}
	var eh *ehInfo
	if len(fb.invokes) > 0 {
		if eh, err = fb.ehInfo(ranges); err != nil {
			return err
		}
	}
	if dump {
		fmt.Fprintf(dw, "=== SSA of %s after compilation ===\n%s\n", fb.sym.name, fb.f.String())
		fmt.Fprintf(dw, "=== assembly of %s ===\n%s\n", fb.sym.name, asm.String())
	}
	saved := fb.savedRegs()
	u, err := fb.funcUnit(eh, saved)
	if err != nil {
		return err
	}
	fb.m.addFunc(fb.sym, u)
	fb.release()
	return nil
}

// release returns the builder's scratch state for reuse by later
// functions.
func (fb *FunctionBuilder) release() {
	st := fb.st
	clear(fb.blocks)
	clear(fb.fwdRefs)
	st.varTypes, st.fwdRefs, st.blocks = fb.varTypes[:0], fb.fwdRefs[:0], fb.blocks[:0]
	st.cache.Reset()
	fb.st, fb.f, fb.blocks, fb.fwdRefs, fb.varTypes = nil, nil, nil, nil, nil
	putState(st)
}

// savedRegs finds where a C-convention function keeps the callee-saved
// registers it received as hidden parameters: the spill slots of the
// hidden values, as offsets from the CFA. A hidden value live across a
// call is necessarily spilled before the call, so the locations are valid
// at every call site, which is where unwinding passes through the frame.
func (fb *FunctionBuilder) savedRegs() []savedReg {
	if fb.sig.Conv != CCall {
		return nil
	}
	dwarf := map[int64]uint8{cNumIntArgRegs: 3, cNumIntArgRegs + 1: 12, cNumIntArgRegs + 2: 13} // rbx, r12, r13
	var out []savedReg
	for _, b := range fb.f.Blocks {
		for _, v := range b.Values {
			if v.Op != ssa.OpStoreReg || v.Args[0].Op != ssa.OpArgIntReg {
				continue
			}
			dw, ok := dwarf[v.Args[0].AuxInt]
			if !ok || int(v.ID) >= len(fb.f.RegAlloc) {
				continue
			}
			slot, ok := fb.f.RegAlloc[v.ID].(ssa.LocalSlot)
			if !ok {
				continue
			}
			// Slot address = body SP + frame + FrameOffset; CFA = body SP +
			// frame + 8 (saved BP) + 8 (return address).
			out = append(out, savedReg{dw: dw, cfaOff: slot.N.FrameOffset() + slot.Off - 16})
		}
	}
	return out
}

// ehInfo builds the exception-handling description of the compiled
// function from the code ranges of its invoke calls and landing pads.
func (fb *FunctionBuilder) ehInfo(ranges []ssagen.InvokeRange) (*ehInfo, error) {
	pers := fb.personality
	if pers == nil {
		if fb.m.opts.Personality == "" {
			return nil, fmt.Errorf("%s: uses Invoke but has no personality routine (SetPersonality / Options.Personality)", fb.sym.name)
		}
		pers = fb.m.DeclareFunc(fb.m.opts.Personality, personalitySig, Global, Default)
	}
	eh := &ehInfo{personality: pers}
	for i, iv := range fb.invokes {
		r := ranges[i]
		if r.Start < 0 {
			// The invoke was in a block the optimizer proved dead.
			continue
		}
		eh.sites = append(eh.sites, callSite{start: r.Start, end: r.End, pad: r.Pad, catch: fb.catchAll[iv.unwind]})
	}
	if len(eh.sites) == 0 {
		return nil, nil // every invoke was dead: no LSDA needed
	}
	return eh, nil
}

// dumpWanted reports whether the SSA of the named function should be dumped
// (Options.DumpSSA or the GORUSTC_SSADUMP environment variable, a
// comma-separated list of function names; "*" dumps everything).
func (m *Module) dumpWanted(name string) bool {
	for _, list := range []string{m.opts.DumpSSA, os.Getenv("GORUSTC_SSADUMP")} {
		for _, n := range strings.Split(list, ",") {
			if n != "" && (n == name || n == "*") {
				return true
			}
		}
	}
	return false
}

func (m *Module) dumpWriter() io.Writer {
	if m.opts.DumpWriter != nil {
		return m.opts.DumpWriter
	}
	return os.Stderr
}

// SrcLoc is a source location recorded with SetSrcLoc.
type SrcLoc struct {
	File      string
	Line, Col uint32
}

// SetSrcLoc sets the source location attributed to subsequently created
// instructions and terminators. Locations do not affect the generated code;
// they appear in SSA and assembly dumps. Each function can distinguish up
// to about a million distinct consecutive locations; later ones are
// attributed to the last.
func (fb *FunctionBuilder) SetSrcLoc(file string, line, col uint32) {
	l := SrcLoc{file, line, col}
	if n := len(fb.locs); n > 0 && fb.locs[n-1] == l {
		return
	}
	fb.locs = append(fb.locs, l)
	fb.pos = locPos(len(fb.locs))
}

// posString describes a position of this function for dumps.
func (fb *FunctionBuilder) posString(p src.XPos) string {
	i := int(p.Line()) - 1
	if !p.IsKnown() || i < 0 || i >= len(fb.locs) {
		return ""
	}
	l := fb.locs[i]
	return fmt.Sprintf("%s:%d:%d", l.File, l.Line, l.Col)
}

// bugf reports a broken invariant (misuse of the API or an internal error).
func bugf(format string, args ...any) {
	rbase.Bugf("backend: "+format, args...)
}
