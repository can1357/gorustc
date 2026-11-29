package codegen

import (
	"sync"

	"cmd/compile/internal/rust/backend"
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// This file is a port of rustc_codegen_ssa/src/mir/mod.rs (codegen_mir,
// allocate_local, arg_local_refs) and locals.rs.

// localKind is the variant of a localRef (rustc LocalRef).
type localKind uint8

const (
	// localPlace: the local lives in memory at place (a stack slot, the
	// incoming pointer of an indirect argument, or the sret pointer).
	localPlace localKind = iota
	// localOperand: the local lives in backend variables.
	localOperand
)

// localRef is where a MIR local lives.
type localRef struct {
	kind  localKind
	place placeRef
	// vars are the component variables of an operand local: the
	// halves of the first scalar (one variable, or lo and hi for 128-bit
	// integers), then those of the second scalar of a pair. ZSTs have
	// none.
	vars []backend.Variable
}

// fnCx is the state of the code generation of one function (rustc
// FunctionCx). It is used by one goroutine.
type fnCx struct {
	cx    *crateCx
	tcx   *middle.Ctxt
	fb    *backend.FunctionBuilder
	inst  ty.Instance
	mir   *mir.Body
	fnAbi *layout.FnAbi
	lcx   middle.LayoutCx
	c     bool // C calling convention
	// crate is the crate whose session flags RuntimeChecks read
	// (middle.CodegenCrateOf).
	crate base.CrateNum

	localLayouts []layout.TyAndLayout
	locals       []localRef
	reachable    []bool
	blocks       []*backend.Block
	queued       []bool
	work         []mir.BasicBlock
	varArena     []backend.Variable
	indirectArgs []backend.Value
	opsBuf       []operandRef
	movesBuf     []bool
	valsBuf      []backend.Value

	// mem marks the locals that live in memory (memoryLocals).
	mem []bool
	// scratch holds the slices of the previous function between uses.
	scratch fnScratch

	span      base.Span // span of the statement being generated
	retPtr    backend.Value
	callerLoc backend.Value // the #[track_caller] location argument, if any
	tr        *tracer
}

// layoutOf returns the layout of a monomorphic type.
func (fx *fnCx) layoutOf(t *ty.Ty) layout.TyAndLayout {
	l, err := fx.tcx.LayoutOf(codegenEnv, t)
	if err != nil {
		base.Unsupportedf(fx.span, "codegen: layout of %v: %v", t, err)
	}
	return l
}

// layoutOf is the crate-level variant used outside functions.
func layoutOf(tcx *middle.Ctxt, t *ty.Ty, span base.Span) layout.TyAndLayout {
	l, err := tcx.LayoutOf(codegenEnv, t)
	if err != nil {
		base.Unsupportedf(span, "codegen: layout of %v: %v", t, err)
	}
	return l
}

// monomorphize instantiates a type read from the instance's MIR with the
// instance's generic arguments and normalizes it (rustc
// FunctionCx::monomorphize). Function bodies are not instantiated as a
// whole: every type codegen reads from the MIR goes through here (local
// declarations, projection types, constants, callee and destination
// types of calls), everything else derives from their layouts.
func (fx *fnCx) monomorphize(t *ty.Ty) *ty.Ty {
	if t.Flags()&(ty.HasParam|ty.HasAlias) == 0 {
		return t
	}
	return mirutil.Monomorphize(fx.tcx, fx.inst, codegenEnv, t)
}

// monoConst is monomorphize for a MIR constant.
func (fx *fnCx) monoConst(c mir.Const) mir.Const {
	const f = ty.HasParam | ty.HasAlias
	needs := c.Ty.Flags()&f != 0
	switch c.Kind {
	case mir.ConstTy:
		needs = needs || c.TyConst.Flags()&f != 0
	case mir.ConstUnevaluated:
		needs = needs || c.Uneval.Args.Flags()&f != 0
	}
	if !needs {
		return c
	}
	return mirutil.MonomorphizeMirConst(fx.tcx, fx.inst, codegenEnv, c)
}

// operandTy returns the monomorphized type of a MIR operand.
func (fx *fnCx) operandTy(o *mir.Operand) *ty.Ty {
	return fx.monomorphize(mirutil.OperandTy(fx.tcx, fx.mir.LocalDecls, o))
}

// placeTy returns the monomorphized type of a MIR place.
func (fx *fnCx) placeTy(p mir.Place) *ty.Ty {
	return fx.monomorphize(mirutil.PlaceTyOf(fx.tcx, fx.mir.LocalDecls, p).Ty)
}

// monoBody returns the MIR of inst instantiated and normalized as a whole,
// for the code that reads it outside a fnCx (naked functions).
func monoBody(tcx *middle.Ctxt, inst ty.Instance) *mir.Body {
	b := tcx.InstanceMir(inst.Def)
	if b == nil {
		base.Bugf("codegen: no MIR for %v", inst)
	}
	if b.IsPolymorphic || bodyHasAliases(b) {
		b = mirutil.InstantiateMirAndNormalize(tcx, inst, codegenEnv, b)
	}
	return b
}

// bodyHasAliases reports whether some type of b still needs normalizing.
func bodyHasAliases(b *mir.Body) bool {
	found := false
	mir.VisitTypes(b, func(t *ty.Ty) bool {
		if t.Flags()&ty.HasAlias != 0 {
			found = true
		}
		return !found
	}, func(c *ty.Const) bool {
		if c.Flags()&ty.HasAlias != 0 || c.Kind() == ty.ConstUnevaluated {
			found = true
		}
		return !found
	})
	return found
}

// codegenMir generates the body of inst into fb (rustc codegen_mir).
func (cx *crateCx) codegenMir(tcx *middle.Ctxt, inst ty.Instance, fb *backend.FunctionBuilder, body *mir.Body, fa *layout.FnAbi) {
	fx := fnCxPool.Get().(*fnCx)
	s := fx.scratch
	*fx = fnCx{
		cx: cx, tcx: tcx, fb: fb, inst: inst, mir: body, fnAbi: fa,
		lcx: middle.LayoutCx{Tcx: tcx, Env: codegenEnv}, c: cconv(fa),
		span: body.Span, crate: tcx.CodegenCrateOf(inst),
	}
	fx.tr = cx.trace.tracerFor(fb.Signature(), tcx, inst, body)
	n := body.BasicBlocks.Len()
	nl := len(body.LocalDecls)
	fx.blocks = resized(s.blocks, n)
	fx.queued = resized(s.queued, n)
	fx.work = s.work[:0]
	fx.mem = resized(s.mem, nl)
	fx.locals = resized(s.locals, nl)
	fx.indirectArgs = resized(s.indirectArgs, len(fa.Args))
	fx.varArena = s.varArena[:0]
	fx.opsBuf, fx.movesBuf, fx.valsBuf = s.opsBuf[:0], s.movesBuf[:0], s.valsBuf[:0]
	fx.reachable = mirutil.MonoReachable(tcx, inst, fx.crate, body)

	fx.localLayouts = resized(s.localLayouts, nl)
	for i := range body.LocalDecls {
		fx.span = body.LocalDecls[i].SourceInfo.Span
		fx.localLayouts[i] = fx.layoutOf(fx.monomorphize(body.LocalDecls[i].Ty))
	}
	mem := fx.memoryLocals()
	fx.allocateLocals(mem)
	fx.tr.locals(fx)

	// The entry block of the backend function falls into MIR's start
	// block.
	fb.Jump(fx.llbb(mir.StartBlock))
	for len(fx.work) > 0 {
		bb := fx.work[len(fx.work)-1]
		fx.work = fx.work[:len(fx.work)-1]
		fx.codegenBlock(bb)
	}
	fx.tr.finish()
	fx.release()
}

// fnScratch are the per-function slices of a fnCx, kept across the
// functions one worker compiles (through fnCxPool) so that their backing
// arrays are allocated once per worker instead of once per function.
type fnScratch struct {
	localLayouts []layout.TyAndLayout
	locals       []localRef
	blocks       []*backend.Block
	queued       []bool
	work         []mir.BasicBlock
	mem          []bool
	indirectArgs []backend.Value
	// varArena backs the variable lists of operand locals (varSlice).
	varArena []backend.Variable
	// opsBuf, movesBuf and valsBuf are the argument buffers of the call
	// being generated; a user takes ownership by setting the field to nil
	// and returns the (possibly grown) buffer when done.
	opsBuf   []operandRef
	movesBuf []bool
	valsBuf  []backend.Value
}

// fnCxPool recycles function contexts and their scratch slices.
var fnCxPool = sync.Pool{New: func() any { return new(fnCx) }}

// release clears the references fx holds into the finished function, so
// that the pooled context retains no backend or MIR state, and returns it
// to fnCxPool.
func (fx *fnCx) release() {
	s := fnScratch{
		localLayouts: clearedCap(fx.localLayouts),
		locals:       clearedCap(fx.locals),
		blocks:       clearedCap(fx.blocks),
		queued:       fx.queued[:0],
		work:         fx.work[:0],
		mem:          fx.mem[:0],
		indirectArgs: clearedCap(fx.indirectArgs),
		varArena:     fx.varArena[:0],
		opsBuf:       clearedCap(fx.opsBuf),
		movesBuf:     fx.movesBuf[:0],
		valsBuf:      clearedCap(fx.valsBuf),
	}
	*fx = fnCx{scratch: s}
	fnCxPool.Put(fx)
}

// resized returns s with length n and every element zero, reusing its
// backing array when it is large enough.
func resized[T any](s []T, n int) []T {
	if cap(s) < n {
		return make([]T, n)
	}
	s = s[:n]
	clear(s)
	return s
}

// clearedCap zeroes the whole backing array of s (dropping the pointers
// it holds) and returns it empty.
func clearedCap[T any](s []T) []T {
	s = s[:cap(s)]
	clear(s)
	return s[:0]
}

// varSlice returns a fresh list of n variables carved from the
// function's variable arena.
func (fx *fnCx) varSlice(n int) []backend.Variable {
	a := fx.varArena
	if len(a)+n > cap(a) {
		a = make([]backend.Variable, 0, max(256, n))
	}
	s := a[len(a) : len(a)+n : len(a)+n]
	fx.varArena = a[:len(a)+n]
	return s
}

// llbb returns the backend block of MIR block bb, queueing it for
// generation.
func (fx *fnCx) llbb(bb mir.BasicBlock) *backend.Block {
	if b := fx.blocks[bb]; b != nil {
		return b
	}
	b := fx.fb.CreateBlock()
	fx.blocks[bb] = b
	if !fx.queued[bb] {
		fx.queued[bb] = true
		fx.work = append(fx.work, bb)
	}
	return b
}

// codegenBlock generates the statements and terminator of bb.
func (fx *fnCx) codegenBlock(bb mir.BasicBlock) {
	fx.fb.SwitchToBlock(fx.blocks[bb])
	d := fx.mir.Block(bb)
	fx.tr.block(bb)
	for i := range d.Statements {
		s := &d.Statements[i]
		fx.span = s.SourceInfo.Span
		fx.tr.stmt(s)
		fx.codegenStatement(s)
	}
	t := d.Term()
	fx.span = t.SourceInfo.Span
	fx.tr.term(t)
	fx.codegenTerminator(bb, t)
}

// newSlot allocates a stack slot for a value of layout l.
func (fx *fnCx) newSlot(l layout.TyAndLayout) placeRef {
	if l.IsUnsized() {
		base.Unsupportedf(fx.span, "codegen: stack slot for unsized %v", l.Ty)
	}
	return fx.newSlotSized(int64(l.Size), l.Align, l)
}

// newSlotSized allocates size bytes with alignment align, typed as l.
func (fx *fnCx) newSlotSized(size int64, align layout.Align, l layout.TyAndLayout) placeRef {
	s := fx.fb.CreateStackSlot(size, int64(align.Bytes()))
	return placeRef{placeValue{ptr: fx.fb.StackAddr(s, 0), align: align}, l}
}

// componentTypes returns the backend types of an operand of layout l, in
// variable order.
func (fx *fnCx) componentTypes(l layout.TyAndLayout, buf *[4]backend.Type) []backend.Type {
	out := buf[:0]
	add := func(s layout.Scalar) {
		t, wide := scalarType(s, fx.span)
		out = append(out, t)
		if wide {
			out = append(out, backend.I64)
		}
	}
	switch l.BackendRepr.Kind {
	case layout.ReprScalar:
		add(l.BackendRepr.A)
	case layout.ReprScalarPair:
		add(l.BackendRepr.A)
		add(l.BackendRepr.B)
	}
	return out
}

// newOperandLocal declares the variables of an operand local.
func (fx *fnCx) newOperandLocal(l layout.TyAndLayout) localRef {
	var buf [4]backend.Type
	ts := fx.componentTypes(l, &buf)
	if len(ts) == 0 {
		return localRef{kind: localOperand}
	}
	vars := fx.varSlice(len(ts))
	for i, t := range ts {
		vars[i] = fx.fb.DeclareVar(t)
	}
	return localRef{kind: localOperand, vars: vars}
}

// allocateLocals sets up every local: the return place, the arguments from
// the incoming parameters, and the other locals.
func (fx *fnCx) allocateLocals(mem []bool) {
	b := fx.mir
	params := fx.fb.Params()
	pi := 0
	if fx.fnAbi.Ret.Mode.Kind == layout.PassIndirect {
		fx.retPtr = params[0]
		pi = 1
	}
	for l := range b.LocalDecls {
		lay := fx.localLayouts[l]
		switch {
		case l == 0 && fx.fnAbi.Ret.Mode.Kind == layout.PassIndirect:
			fx.locals[0] = localRef{kind: localPlace, place: placeRef{placeValue{ptr: fx.retPtr, align: lay.Align}, lay}}
		case l >= 1 && l <= b.ArgCount:
			// Arguments are set up below.
		case mem[l]:
			if lay.IsUnsized() {
				base.Unsupportedf(b.LocalDecls[l].SourceInfo.Span, "codegen: unsized local %v of type %v", l, lay.Ty)
			}
			fx.locals[l] = localRef{kind: localPlace, place: fx.newSlot(lay)}
		default:
			fx.locals[l] = fx.newOperandLocal(lay)
		}
	}
	ai := 0
	for l := 1; l <= b.ArgCount; l++ {
		lay := fx.localLayouts[l]
		fx.span = b.LocalDecls[l].SourceInfo.Span
		if mir.Local(l) == b.SpreadArg {
			// "rust-call": the tuple argument arrives untupled.
			place := fx.newSlot(lay)
			fx.locals[l] = localRef{kind: localPlace, place: place}
			for f := range lay.Fields.FieldCount() {
				a := &fx.fnAbi.Args[ai]
				ai++
				vals, next := fx.takeParams(params, pi, a)
				pi = next
				fx.storeIncoming(a, vals, fx.projectField(place, f))
			}
			continue
		}
		if fx.fnAbi.CVariadic && ai == len(fx.fnAbi.Args) {
			// The `...` argument: a va_list started over this
			// function's variadic arguments (rustc va_start).
			place := fx.newSlot(lay)
			fx.fb.VaStart(place.ptr)
			fx.locals[l] = localRef{kind: localPlace, place: place}
			continue
		}
		a := &fx.fnAbi.Args[ai]
		vals, next := fx.takeParams(params, pi, a)
		pi = next
		if a.Mode.Kind == layout.PassIndirect {
			fx.indirectArgs[ai] = vals[0]
		}
		ai++
		fx.locals[l] = fx.argLocal(a, vals, mem[l], lay)
	}
	if fx.tcx.RequiresCallerLocation(fx.inst.Def) {
		a := &fx.fnAbi.Args[ai]
		vals, _ := fx.takeParams(params, pi, a)
		fx.callerLoc = vals[0]
	}
}

// numParamValues returns how many backend values argument a occupies.
func (fx *fnCx) numParamValues(a *layout.ArgAbi) int {
	n := 0
	for _, p := range argParams(nil, a, fx.c, fx.span) {
		n += p.NumValues()
	}
	return n
}

// takeParams returns the incoming values of argument a starting at params[pi].
func (fx *fnCx) takeParams(params []backend.Value, pi int, a *layout.ArgAbi) ([]backend.Value, int) {
	n := fx.numParamValues(a)
	return params[pi : pi+n], pi + n
}

// argLocal builds the localRef of an argument from its incoming values
// (rustc arg_local_refs).
func (fx *fnCx) argLocal(a *layout.ArgAbi, vals []backend.Value, mem bool, lay layout.TyAndLayout) localRef {
	switch a.Mode.Kind {
	case layout.PassIndirect:
		p := placeRef{placeValue{ptr: vals[0], align: lay.Align}, lay}
		if !mem {
			lr := fx.newOperandLocal(lay)
			fx.writeOperandVars(lr, fx.loadOperand(p))
			return lr
		}
		return localRef{kind: localPlace, place: p}
	case layout.PassIndirectUnsized:
		return localRef{kind: localPlace, place: placeRef{placeValue{ptr: vals[0], meta: vals[1], align: lay.Align}, lay}}
	case layout.PassIgnore:
		if mem {
			return localRef{kind: localPlace, place: fx.newSlot(lay)}
		}
		return localRef{kind: localOperand}
	case layout.PassDirect, layout.PassPair:
		if !mem {
			lr := fx.newOperandLocal(lay)
			fx.writeOperandVars(lr, fx.incomingOperand(a, vals))
			return lr
		}
	}
	p := fx.newSlot(lay)
	fx.storeIncoming(a, vals, p)
	return localRef{kind: localPlace, place: p}
}

// incomingOperand converts the incoming values of a Direct or Pair
// argument to an operand.
func (fx *fnCx) incomingOperand(a *layout.ArgAbi, vals []backend.Value) operandRef {
	r := a.Layout.BackendRepr
	i := 0
	take := func(s layout.Scalar, ext layout.ArgExtension) val {
		t, wide := scalarType(s, fx.span)
		if wide {
			v := val{vals[i], vals[i+1]}
			i += 2
			return v
		}
		v := vals[i]
		i++
		if v.Type() != t && v.Type().IsInt() && t.IsInt() && v.Type().Size() > t.Size() {
			v = fx.fb.Ireduce(t, v)
		}
		return single(v)
	}
	if a.Mode.Kind == layout.PassDirect {
		return immOperand(take(r.A, a.Mode.Attrs.ArgExt), a.Layout)
	}
	x := take(r.A, layout.ExtNone)
	y := take(r.B, layout.ExtNone)
	return pairOperand(x, y, a.Layout)
}

// storeIncoming stores the incoming values of argument a into place p
// (rustc ArgAbi::store_fn_arg).
func (fx *fnCx) storeIncoming(a *layout.ArgAbi, vals []backend.Value, p placeRef) {
	switch a.Mode.Kind {
	case layout.PassIgnore:
	case layout.PassDirect, layout.PassPair:
		fx.storeOperand(fx.incomingOperand(a, vals), p)
	case layout.PassCast:
		regs := castRegs(a.Mode.Cast, fx.span)
		if castLoadSize(regs) > int64(p.layout.Size) {
			tmp := fx.newSlotSized(castLoadSize(regs), max(p.layout.Align, a.Mode.Cast.Align()), p.layout)
			for i, r := range regs {
				fx.fb.Store(vals[i], tmp.ptr, r.off)
			}
			fx.fb.Memcpy(p.ptr, tmp.ptr, int64(p.layout.Size))
			return
		}
		for i, r := range regs {
			fx.fb.Store(vals[i], p.ptr, r.off)
		}
	case layout.PassIndirect:
		fx.fb.Memcpy(p.ptr, vals[0], int64(p.layout.Size))
	default:
		base.Unsupportedf(fx.span, "codegen: storing unsized argument %v", p.layout.Ty)
	}
}

// readOperandVars reads an operand local.
func (fx *fnCx) readOperandVars(lr localRef, l layout.TyAndLayout) operandRef {
	if len(lr.vars) == 0 {
		return zstOperand(l)
	}
	i := 0
	get := func(s layout.Scalar) val {
		_, wide := scalarType(s, fx.span)
		v := single(fx.fb.Use(lr.vars[i]))
		i++
		if wide {
			v.hi = fx.fb.Use(lr.vars[i])
			i++
		}
		return v
	}
	if l.BackendRepr.Kind == layout.ReprScalar {
		return immOperand(get(l.BackendRepr.A), l)
	}
	a := get(l.BackendRepr.A)
	b := get(l.BackendRepr.B)
	return pairOperand(a, b, l)
}

// writeOperandVars assigns op to an operand local.
func (fx *fnCx) writeOperandVars(lr localRef, op operandRef) {
	if len(lr.vars) == 0 {
		return
	}
	if op.kind == opRef {
		op = fx.loadOperand(placeRef{op.ref, op.layout})
	}
	i := 0
	put := func(v val) {
		fx.fb.Def(lr.vars[i], v.lo)
		i++
		if v.wide() {
			fx.fb.Def(lr.vars[i], v.hi)
			i++
		}
	}
	switch op.kind {
	case opImm:
		put(op.a)
	case opPair:
		put(op.a)
		put(op.b)
	default:
		base.Bugf("codegen: writing a ZST operand to a non-ZST local")
	}
	if i != len(lr.vars) {
		base.Bugf("codegen: operand of %v has %d components, local has %d", op.layout.Ty, i, len(lr.vars))
	}
}
