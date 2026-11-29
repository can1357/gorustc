package consteval

import (
	"fmt"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// The interpreter context (rustc InterpCx with the CompileTimeMachine,
// eval_context.rs and stack.rs). One interp evaluates one global; nested
// globals are evaluated through the query layer by their own interps.

// interp is the state of one evaluation. It is used by one goroutine.
type interp struct {
	tcx *middle.Ctxt
	env ty.TypingEnv
	lcx middle.LayoutCx
	mem memory
	// stack holds the call frames, innermost last.
	stack []frame
	// locals is the slab of every frame's locals; frame f owns
	// locals[f.base : f.base+len(f.body.LocalDecls)].
	locals []localState
	bodies map[bodyKey]*bodyInfo
	// canAccessMutGlobal: statics may read mutable global memory.
	canAccessMutGlobal bool
	// staticDef is the static being initialized (NoDef otherwise).
	staticDef base.DefId
	rootSpan  base.Span
	discrs    map[*ty.AdtDef][]ty.Discr
	// layouts caches layout_of results of this evaluation (cheaper than
	// the query's keyed lookup on the hot path).
	layouts map[*ty.Ty]layout.TyAndLayout
}

// stackLimit is the maximal frame depth. rustc uses the crate's
// recursion_limit (128 by default); valid programs stay within it, so a
// larger limit only changes how invalid programs fail.
const stackLimit = 4096

func newInterp(tcx *middle.Ctxt, env ty.TypingEnv, span base.Span, canAccessMutGlobal bool) *interp {
	ecx := &interp{
		tcx:                tcx,
		env:                env,
		lcx:                middle.LayoutCx{Tcx: tcx, Env: env},
		bodies:             make(map[bodyKey]*bodyInfo),
		canAccessMutGlobal: canAccessMutGlobal,
		staticDef:          base.NoDef,
		rootSpan:           span,
	}
	ecx.mem.init()
	return ecx
}

// ---------------------------------------------------------------------------
// Errors

// interpError aborts an evaluation; it is raised with panic and recovered
// by the query providers (rustc InterpErrorInfo).
type interpError struct {
	tooGeneric bool
	msg        string
	span       base.Span
}

func (e *interpError) Error() string { return e.msg }

// throwf aborts the evaluation with an error at the current location.
func (ecx *interp) throwf(format string, args ...any) {
	panic(&interpError{msg: fmt.Sprintf(format, args...), span: ecx.curSpan()})
}

// throwTooGeneric aborts because the evaluation depends on generic
// parameters (rustc InvalidProgramInfo::TooGeneric).
func (ecx *interp) throwTooGeneric() {
	panic(&interpError{tooGeneric: true, msg: "too generic", span: ecx.curSpan()})
}

// throwHandled propagates the failure of a nested evaluation.
func (ecx *interp) throwHandled(e *mir.ErrorHandled) {
	if e.Kind == mir.TooGeneric {
		ecx.throwTooGeneric()
	}
	msg := e.Msg
	if msg == "" {
		msg = "erroneous constant encountered"
	}
	sp := e.Span
	if sp.IsDummy() {
		sp = ecx.curSpan()
	}
	panic(&interpError{msg: msg, span: sp})
}

// catch runs f and converts an interpreter error into an ErrorHandled.
// Other panics (ICEs, Unsupportedf) propagate.
func catch(f func()) (err *mir.ErrorHandled) {
	defer func() {
		if r := recover(); r != nil {
			ie, ok := r.(*interpError)
			if !ok {
				panic(r)
			}
			if ie.tooGeneric {
				err = &mir.ErrorHandled{Kind: mir.TooGeneric, Span: ie.span}
			} else {
				err = &mir.ErrorHandled{Kind: mir.Reported, Span: ie.span, Msg: ie.msg}
			}
		}
	}()
	f()
	return nil
}

// curSpan returns the span of the statement being executed.
func (ecx *interp) curSpan() base.Span {
	if len(ecx.stack) == 0 {
		return ecx.rootSpan
	}
	fr := &ecx.stack[len(ecx.stack)-1]
	bd := fr.body.Block(fr.block)
	if fr.stmt < len(bd.Statements) {
		return bd.Statements[fr.stmt].SourceInfo.Span
	}
	if bd.Terminator != nil {
		return bd.Terminator.SourceInfo.Span
	}
	return fr.body.Span
}

// ---------------------------------------------------------------------------
// Frames and locals

type bodyKey struct {
	inst     ty.Instance
	promoted mir.OptPromoted
}

// bodyInfo caches what the interpreter derives from a body instantiated
// for one instance: monomorphized local layouts and evaluated constants.
type bodyInfo struct {
	body       *mir.Body
	inst       ty.Instance
	layouts    []layout.TyAndLayout
	haveLayout []bool
	consts     map[*mir.ConstOperand]opTy
}

// frame is one call frame (rustc Frame).
type frame struct {
	info  *bodyInfo
	body  *mir.Body
	base  int
	block mir.BasicBlock
	stmt  int
	// ret is where the return value goes; retBlock the block to
	// continue at in the caller (NoBlock if the call cannot return).
	ret      placeTy
	retBlock mir.BasicBlock
	// stop marks the root frame of the evaluation.
	stop bool
	// callerLoc is the caller location passed to a #[track_caller]
	// function (a pointer to a core::panic::Location).
	callerLoc    mir.Scalar
	hasCallerLoc bool
}

// localState is the value of one local (rustc LocalState): dead, an
// immediate, or a place in memory once its address was taken or its
// layout needs memory.
type localState struct {
	live  bool
	inMem bool
	imm   immediate
	mp    mplace
}

func (ecx *interp) bodyInfoFor(inst ty.Instance, promoted mir.OptPromoted, body *mir.Body) *bodyInfo {
	k := bodyKey{inst, promoted}
	if bi := ecx.bodies[k]; bi != nil {
		return bi
	}
	n := len(body.LocalDecls)
	bi := &bodyInfo{body: body, inst: inst, layouts: make([]layout.TyAndLayout, n), haveLayout: make([]bool, n)}
	ecx.bodies[k] = bi
	return bi
}

func (ecx *interp) frame() *frame { return &ecx.stack[len(ecx.stack)-1] }

// curInfo returns the body of the current frame; nil for an interpreter
// without a stack (the [Ecx] of MIR optimizations), whose types are used
// as they are.
func (ecx *interp) curInfo() *bodyInfo {
	if len(ecx.stack) == 0 {
		return nil
	}
	return ecx.frame().info
}

// pushFrame pushes a frame for body with all locals live and uninit
// (rustc push_stack_frame_raw + push_stack_frame_done; locals without
// StorageLive are always live, others are re-initialized by StorageLive).
func (ecx *interp) pushFrame(bi *bodyInfo, ret placeTy, retBlock mir.BasicBlock, stop bool) {
	if len(ecx.stack) >= stackLimit {
		ecx.throwf("reached the configured maximum number of stack frames")
	}
	base := len(ecx.locals)
	n := len(bi.body.LocalDecls)
	for range n {
		ecx.locals = append(ecx.locals, localState{live: true})
	}
	ecx.stack = append(ecx.stack, frame{info: bi, body: bi.body, base: base, ret: ret, retBlock: retBlock, stop: stop})
}

// popFrame removes the innermost frame and frees its locals' memory. The
// root frame of an evaluation leaks its locals (rustc
// ReturnContinuation::Stop { cleanup: false }): the final value may point
// to them, and interning keeps what is reachable.
func (ecx *interp) popFrame() frame {
	fr := ecx.stack[len(ecx.stack)-1]
	if !fr.stop {
		for i := fr.base; i < len(ecx.locals); i++ {
			if ls := &ecx.locals[i]; ls.live && ls.inMem {
				ecx.deallocate(ls.mp.ptr, memStack)
			}
		}
	}
	ecx.locals = ecx.locals[:fr.base]
	ecx.stack = ecx.stack[:len(ecx.stack)-1]
	return fr
}

func (ecx *interp) local(fi int, l mir.Local) *localState {
	return &ecx.locals[ecx.stack[fi].base+int(l)]
}

// localLayout returns the monomorphized layout of local l of frame fi.
func (ecx *interp) localLayout(fi int, l mir.Local) layout.TyAndLayout {
	bi := ecx.stack[fi].info
	if bi.haveLayout[l] {
		return bi.layouts[l]
	}
	t := ecx.monoTy(bi, bi.body.LocalDecls[l].Ty)
	lay := ecx.layoutOf(t)
	bi.layouts[l], bi.haveLayout[l] = lay, true
	return lay
}

func (ecx *interp) storageLive(l mir.Local) {
	fi := len(ecx.stack) - 1
	ls := ecx.local(fi, l)
	if ls.live && ls.inMem {
		ecx.deallocate(ls.mp.ptr, memStack)
	}
	*ls = localState{live: true}
}

func (ecx *interp) storageDead(l mir.Local) {
	fi := len(ecx.stack) - 1
	ls := ecx.local(fi, l)
	if ls.live && ls.inMem {
		ecx.deallocate(ls.mp.ptr, memStack)
	}
	*ls = localState{}
}

// ---------------------------------------------------------------------------
// Types and layouts

const monoFlags = ty.HasParam | ty.HasAlias

// monoTy instantiates a type of bi's body with the instance's args and
// normalizes it (rustc instantiate_from_frame_and_normalize_erasing_regions).
func (ecx *interp) monoTy(bi *bodyInfo, t *ty.Ty) *ty.Ty {
	if t.Flags()&monoFlags == 0 {
		return t
	}
	r, ok := ecx.tryMono(bi, t)
	if !ok {
		ecx.throwTooGeneric()
	}
	return r
}

func (ecx *interp) tryMono(bi *bodyInfo, t *ty.Ty) (*ty.Ty, bool) {
	if bi != nil && bi.inst.Def.HasPolymorphicMirBody() {
		t = ty.Instantiate(t, bi.inst.Args)
	}
	return ecx.tcx.TryNormalizeErasingRegions(ecx.env, t)
}

// monoArgs is monoTy for generic arguments.
func (ecx *interp) monoArgs(bi *bodyInfo, a ty.GenericArgs) ty.GenericArgs {
	if a.Flags()&monoFlags == 0 {
		return a
	}
	if bi.inst.Def.HasPolymorphicMirBody() {
		a = ty.Instantiate(a, bi.inst.Args)
	}
	out := make([]ty.GenericArg, a.Len())
	for i, g := range a.Slice() {
		n, ok := ecx.tcx.TryNormalizeGenericArgAfterErasingRegions(ecx.env, g)
		if !ok {
			ecx.throwTooGeneric()
		}
		out[i] = n
	}
	return ty.NewArgs(out...)
}

// layoutOf returns the layout of t, aborting with TooGeneric or an error
// when it is unavailable.
func (ecx *interp) layoutOf(t *ty.Ty) layout.TyAndLayout {
	if l, ok := ecx.layouts[t]; ok {
		return l
	}
	l, err := ecx.tcx.LayoutOf(ecx.env, t)
	if err != nil {
		if err.Kind == layout.LayoutTooGeneric || t.HasParam() {
			ecx.throwTooGeneric()
		}
		ecx.throwf("%v", err)
	}
	if ecx.layouts == nil {
		ecx.layouts = make(map[*ty.Ty]layout.TyAndLayout)
	}
	ecx.layouts[t] = l
	return l
}

func (ecx *interp) fieldLayout(l layout.TyAndLayout, i int) layout.TyAndLayout {
	return ecx.lcx.FieldOf(l, i)
}

func (ecx *interp) variantLayout(l layout.TyAndLayout, v int) layout.TyAndLayout {
	return ecx.lcx.ForVariantOf(l, v)
}

func (ecx *interp) boolLayout() layout.TyAndLayout { return ecx.layoutOf(ty.Types.Bool) }
func (ecx *interp) unitLayout() layout.TyAndLayout { return ecx.layoutOf(ty.Types.Unit) }

// ---------------------------------------------------------------------------
// The main loop

// run executes until the stack is back to depth frames.
func (ecx *interp) run(depth int) {
	for len(ecx.stack) > depth {
		ecx.step()
	}
}

// step executes one statement or terminator (rustc step).
func (ecx *interp) step() {
	fi := len(ecx.stack) - 1
	fr := &ecx.stack[fi]
	bd := fr.body.Block(fr.block)
	if fr.stmt < len(bd.Statements) {
		ecx.evalStatement(&bd.Statements[fr.stmt])
		ecx.stack[fi].stmt++
		return
	}
	ecx.evalTerminator(bd.Term())
}

// goToBlock continues the current frame at bb.
func (ecx *interp) goToBlock(bb mir.BasicBlock) {
	fr := ecx.frame()
	fr.block, fr.stmt = bb, 0
}

// ---------------------------------------------------------------------------
// Source locations

// locationTriple returns the file, line and 1-based column of the
// outermost macro call site of sp (rustc location_triple_for_span): the
// file is named as diagnostics name it, and the column counts display
// width (rustc col_display: a tab is 4 columns, wide characters 2).
//
// rustc evaluates in the crate that defines the global being evaluated
// (the root frame's item), where its own files have their text; a file of
// another crate is imported there without its text, so the column falls
// back to characters and the name goes through the crate's metadata.
//
// def is the item whose body sp is in: the result embeds absolute source
// positions, so the read of that owner's position is recorded for
// incremental invalidation.
func (ecx *interp) locationTriple(sp base.Span, def base.DefId) (string, uint32, uint32) {
	if def != base.NoDef {
		ecx.tcx.RecordOwnerPos(ecx.tcx.TypeckRoot(def))
	}
	top := sp
	if sp.Ctxt != base.RootCtxt {
		if c, ok := sp.Ctxt.OuterExpn().ExpansionCause(); ok {
			top = c
		}
	}
	sm := ecx.tcx.Sess().Sources
	if sm == nil || top.IsDummy() {
		return "<unknown>", 0, 0
	}
	f := sm.File(top.Lo)
	if f == nil {
		return "<unknown>", 0, 0
	}
	evalCrate := ecx.tcx.LocalCrate()
	if len(ecx.stack) > 0 {
		evalCrate = ecx.stack[0].info.inst.DefId().Krate
	}
	local := f.Krate == evalCrate
	var line, col int
	if local {
		line, col = f.DisplayCol(top.Lo)
	} else {
		line, col = f.CharLineCol(top.Lo)
	}
	name := f.Path
	if g := ecx.tcx.Sess().Graph; g != nil && int(f.Krate) < len(g.Crates) && g.Crates[f.Krate] != nil {
		c := g.Crates[f.Krate]
		if local {
			name = c.FileNameAt(f.Path, session.RemapDiagnostics)
		} else {
			name = c.ImportedFileName(f.Path, c.DisplayPath(f.Path), session.RemapDiagnostics)
		}
	}
	return name, uint32(line), uint32(col)
}
