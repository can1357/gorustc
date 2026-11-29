package mirxform

// Port of rustc_mir_transform/src/inline.rs (and the checks of
// check_inline.rs it uses): the MIR inliner. Inline inlines small callees
// chosen by a cost model; ForceInline inlines `#[rustc_force_inline]`
// callees unconditionally.
//
// Attributes this target does not model (sanitizers, instruction_set)
// are equal for every function, so their compatibility checks always
// pass. Statement debuginfos and tainted bodies do not exist in this MIR.

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

const (
	historyDepthLimit = 20
	topDownDepthLimit = 5
)

var (
	// passInline is rustc's Inline: -Zinline-mir, else off at
	// mir-opt-level 0 and 1, on at 2 for -Copt-level=2/3, on from 3.
	passInline = &pass{name: "Inline", run: runInline, policy: inlinePolicy}
	// passForceInline is rustc's ForceInline: forced inlining is part of
	// MIR semantics, so it is required.
	passForceInline = &pass{name: "ForceInline", run: runForceInline}
)

func inlinePolicy(c *passCtx) bool {
	if c.opts.InlineMir >= 0 {
		return c.opts.InlineMir != 0
	}
	switch c.mirOptLevel {
	case 0, 1:
		return false
	case 2:
		return c.optimizeMore()
	}
	return true
}

func runInline(tcx *middle.Ctxt, body *mir.Body) {
	if inline(tcx, body, newNormalInliner(tcx, body)) {
		simplifyCfg(tcx, body)
	}
}

func runForceInline(tcx *middle.Ctxt, body *mir.Body) {
	if inline(tcx, body, &forceInliner{inlinerBase: newInlinerBase(tcx, body)}) {
		simplifyCfg(tcx, body)
	}
}

// forceInlineForCallee reports whether def is `#[rustc_force_inline]`
// (rustc ForceInline::should_run_pass_for_callee).
func forceInlineForCallee(tcx *middle.Ctxt, def base.DefId) bool {
	return tcx.CodegenFnAttrs(def).Inline == middle.InlineForce
}

// callSite is a call the inliner considers.
type callSite struct {
	callee     ty.Instance
	fnSig      *ty.FnSig
	block      mir.BasicBlock
	sourceInfo mir.SourceInfo
}

// inliner is rustc's Inliner trait: the policy differences between the
// normal and the forced inliner. Reasons are "" for success.
type inliner interface {
	base() *inlinerBase
	shouldInlineForCallee(def base.DefId) bool
	checkCodegenAttributesExtra(calleeAttrs *middle.CodegenFnAttrs) string
	checkCallerMirBody(body *mir.Body) bool
	checkCalleeMirBody(cs *callSite, calleeBody *mir.Body, calleeAttrs *middle.CodegenFnAttrs) string
	onInlineSuccess(cs *callSite, caller *mir.Body, start, end mir.BasicBlock)
	onInlineFailure(cs *callSite, reason string)
}

// inlinerBase is the state both inliners share.
type inlinerBase struct {
	tcx *middle.Ctxt
	env ty.TypingEnv
	// def is the caller.
	def base.DefId
	// history is the stack of inlined callees. Only DefIds are checked,
	// to avoid inlining polymorphic recursion; DefIds are finite, so
	// this bounds the recursion.
	history []base.DefId
	changed bool
}

func newInlinerBase(tcx *middle.Ctxt, body *mir.Body) inlinerBase {
	return inlinerBase{tcx: tcx, env: bodyTypingEnv(tcx, body), def: body.Source.DefId()}
}

func (b *inlinerBase) base() *inlinerBase { return b }

func (b *inlinerBase) inHistory(def base.DefId) bool {
	for _, h := range b.history {
		if h == def {
			return true
		}
	}
	return false
}

// forceInliner is rustc's ForceInliner.
type forceInliner struct{ inlinerBase }

func (f *forceInliner) shouldInlineForCallee(def base.DefId) bool {
	return forceInlineForCallee(f.tcx, def)
}

func (f *forceInliner) checkCodegenAttributesExtra(*middle.CodegenFnAttrs) string { return "" }

func (f *forceInliner) checkCallerMirBody(*mir.Body) bool { return true }

func (f *forceInliner) checkCalleeMirBody(*callSite, *mir.Body, *middle.CodegenFnAttrs) string {
	return ""
}

func (f *forceInliner) onInlineSuccess(cs *callSite, caller *mir.Body, start, end mir.BasicBlock) {
	f.changed = true
	f.history = append(f.history, cs.callee.DefId())
	processBlocks(f, caller, start, end)
	f.history = f.history[:len(f.history)-1]
}

// onInlineFailure: rustc reports an error; input programs compile under
// rustc, so a failure here is a gorustc bug.
func (f *forceInliner) onInlineFailure(cs *callSite, reason string) {
	if f.tcx.CodegenInstanceAttrs(cs.callee.Def).Inline != middle.InlineForce {
		base.Bugf("mirxform: ForceInline failure on item without required inlining")
	}
	base.Bugf("mirxform: `%s` could not be inlined into `%s` but is required to be inlined: %s",
		f.tcx.DefPathStr(cs.callee.DefId()), f.tcx.DefPathStr(f.def), reason)
}

// normalInliner is rustc's NormalInliner.
type normalInliner struct {
	inlinerBase
	// topDownCounter counts the multi-call callsites inlined for the
	// top-level call, limiting super-linear growth.
	topDownCounter int
	// callerIsInlineForwarder: the caller is #[inline] and just calls
	// another function, so inline less into it as it will be inlined.
	callerIsInlineForwarder bool
}

func newNormalInliner(tcx *middle.Ctxt, body *mir.Body) *normalInliner {
	b := newInlinerBase(tcx, body)
	inl := tcx.CodegenFnAttrs(b.def).Inline
	return &normalInliner{
		inlinerBase:             b,
		callerIsInlineForwarder: (inl == middle.InlineHint || inl == middle.InlineAlways || inl == middle.InlineForce) && bodyIsForwarder(body),
	}
}

func (n *normalInliner) pastDepthLimit() bool {
	return len(n.history) > historyDepthLimit || n.topDownCounter > topDownDepthLimit
}

func (n *normalInliner) shouldInlineForCallee(base.DefId) bool { return true }

func (n *normalInliner) checkCodegenAttributesExtra(a *middle.CodegenFnAttrs) string {
	if n.pastDepthLimit() && a.Inline == middle.InlineNone {
		return "Past depth limit so not inspecting unmarked callee"
	}
	return ""
}

// checkCallerMirBody avoids inlining into coroutines: their optimized MIR
// is used for layout computation, which can create a query cycle.
func (n *normalInliner) checkCallerMirBody(body *mir.Body) bool { return body.Coroutine == nil }

func (n *normalInliner) checkCalleeMirBody(cs *callSite, calleeBody *mir.Body, _ *middle.CodegenFnAttrs) string {
	tcx := n.tcx
	nblocks := calleeBody.BasicBlocks.Len()
	if n.pastDepthLimit() && nblocks > 1 {
		return "Not inlining multi-block body as we're past a depth limit"
	}
	opts := crateMirOptions(tcx, n.def.Krate)
	var threshold int
	switch {
	case n.callerIsInlineForwarder || n.pastDepthLimit():
		threshold = optOr(opts.InlineMirForwarderThreshold, 30)
	case tcx.CrossCrateInlinable(cs.callee.DefId()):
		threshold = optOr(opts.InlineMirHintThreshold, 100)
	default:
		threshold = optOr(opts.InlineMirThreshold, 50)
	}
	// Bonus for functions with few blocks: even very small functions
	// normally have two or three.
	if nblocks <= 3 {
		threshold += threshold / 4
	}

	checker := newCostChecker(tcx, n.env, &cs.callee, calleeBody, n.def.Krate)
	checker.addFunctionLevelCosts()

	// Traverse the MIR manually to account for the effects of inlining
	// on the CFG.
	work := []mir.BasicBlock{mir.StartBlock}
	visited := make([]bool, nblocks)
	for len(work) > 0 {
		bb := work[len(work)-1]
		work = work[:len(work)-1]
		if visited[bb] {
			continue
		}
		visited[bb] = true
		checker.visitBlock(bb)
		term := calleeBody.Block(bb).Term()
		switch k := term.Kind.(type) {
		case *mir.Drop:
			work = append(work, k.Target)
			// If the place doesn't need dropping, it is a goto.
			t := middle.InstantiateMir(cs.callee, mirutil.PlaceTyOf(tcx, calleeBody.LocalDecls, k.Place).Ty)
			if tcx.NeedsDrop(n.env, t) && k.Unwind.Kind == mir.UnwindCleanup {
				work = append(work, k.Unwind.Block)
			}
		case *mir.TailCall:
			return "can't inline functions with tail calls"
		default:
			work = mir.AppendSuccessors(work, term)
		}
	}
	// The threshold also applies to #[inline(always)]: such functions are
	// often very large and poor MIR inlining candidates.
	if checker.cost() <= threshold {
		return ""
	}
	return "cost above threshold"
}

func (n *normalInliner) onInlineSuccess(cs *callSite, caller *mir.Body, start, end mir.BasicBlock) {
	n.changed = true
	calls := 0
	for bb := start; bb < end; bb++ {
		if isCallLike(caller.Block(bb).Term()) {
			calls++
		}
	}
	if calls > 1 {
		n.topDownCounter++
	}
	n.history = append(n.history, cs.callee.DefId())
	processBlocks(n, caller, start, end)
	n.history = n.history[:len(n.history)-1]
	if len(n.history) == 0 {
		n.topDownCounter = 0
	}
}

func (n *normalInliner) onInlineFailure(*callSite, string) {}

// optOr is `opt.unwrap_or(dflt)` for the -1-means-unset options.
func optOr(v, dflt int) int {
	if v < 0 {
		return dflt
	}
	return v
}

// inline runs inliner over body and reports whether it changed.
func inline(tcx *middle.Ctxt, body *mir.Body, inl inliner) bool {
	// Only inline into fn bodies.
	if !tcx.BodyOwnerKind(body.Source.DefId()).IsFnOrClosure() {
		return false
	}
	if !inl.checkCallerMirBody(body) {
		return false
	}
	processBlocks(inl, body, mir.StartBlock, mir.BasicBlock(body.BasicBlocks.Len()))
	return inl.base().changed
}

// processBlocks tries to inline the call terminating each block in
// [start, end).
func processBlocks(inl inliner, caller *mir.Body, start, end mir.BasicBlock) {
	for bb := start; bb < end; bb++ {
		if caller.Block(bb).IsCleanup {
			continue
		}
		found, ok := resolveCallsite(inl, caller, bb)
		if !ok {
			continue
		}
		// Only resolved call sites escape to the heap.
		cs := new(callSite)
		*cs = found
		newStart, newEnd, reason := tryInlining(inl, caller, cs)
		if reason != "" {
			inl.onInlineFailure(cs, reason)
			continue
		}
		inl.onInlineSuccess(cs, caller, newStart, newEnd)
	}
}

// resolveCallsite returns the direct call to a resolvable function that
// ends block bb.
func resolveCallsite(inl inliner, caller *mir.Body, bb mir.BasicBlock) (callSite, bool) {
	b := inl.base()
	tcx := b.tcx
	term := caller.Block(bb).Term()
	call, ok := term.Kind.(*mir.Call)
	if !ok {
		return callSite{}, false
	}
	funcTy := mirutil.OperandTy(tcx, caller.LocalDecls, &call.Func)
	if funcTy.Kind() != ty.FnDef {
		return callSite{}, false
	}
	def := funcTy.DefId()
	if !inl.shouldInlineForCallee(def) {
		return callSite{}, false
	}
	// To resolve an instance its args have to be fully normalized.
	args, ok := middle.TryNormalizeErasingRegionsOf(tcx, b.env, funcTy.Args())
	if !ok {
		return callSite{}, false
	}
	callee, ok := tcx.TryResolveInstance(b.env, def, args)
	if !ok {
		return callSite{}, false
	}
	switch callee.Def.Tag {
	case ty.InstVirtual:
		return callSite{}, false
	case ty.InstIntrinsic:
		intr := tcx.Intrinsic(def)
		if intr.MustBeOverridden {
			return callSite{}, false // intrinsic without fallback body
		}
		if !isFallbackIntrinsic(intr.Name) {
			return callSite{}, false // the backend may want to override it
		}
		// The callee is the fallback body.
		callee = ty.Instance{Def: ty.Item(def), Args: callee.Args}
	}
	if b.inHistory(callee.DefId()) {
		return callSite{}, false
	}
	fnSig := tcx.FnSigInstantiated(def, args)
	// The body inlined must agree with the ABI of the trait item it
	// implements.
	if callee.Def.Tag == ty.InstItem && tcx.DefKind(callee.Def.Def) == base.DefAssocFn &&
		tcx.FnSig(callee.Def.Def).Abi() != fnSig.Abi() {
		return callSite{}, false
	}
	return callSite{
		callee: callee, fnSig: fnSig, block: bb,
		sourceInfo: mir.SourceInfo{Span: call.FnSpan, Scope: term.SourceInfo.Scope},
	}, true
}

// isFallbackIntrinsic reports whether the backend uses the fallback body
// of intrinsic name (rustc Session::fallback_intrinsics, as the LLVM
// backend sets it).
func isFallbackIntrinsic(name string) bool { return name == "type_id_eq" }

// tryInlining inlines cs into caller and returns the new blocks, or the
// reason it did not.
func tryInlining(inl inliner, caller *mir.Body, cs *callSite) (start, end mir.BasicBlock, reason string) {
	b := inl.base()
	tcx := b.tcx
	if r := checkMirIsAvailable(inl, caller, cs.callee); r != "" {
		return 0, 0, r
	}
	calleeAttrs := tcx.CodegenInstanceAttrs(cs.callee.Def)
	if r := isInlineValidOnFn(tcx, cs.callee.DefId()); r != "" {
		return 0, 0, r
	}
	if r := checkCodegenAttributes(inl, cs, calleeAttrs); r != "" {
		return 0, 0, r
	}
	call := caller.Block(cs.block).Term().Kind.(*mir.Call)
	destTy := mirutil.PlaceTyOf(tcx, caller.LocalDecls, call.Destination).Ty
	for i := range call.Args {
		// Inlining unsized params would create unsized locals.
		if !tcx.IsSized(b.env, mirutil.OperandTy(tcx, caller.LocalDecls, &call.Args[i].Node)) {
			return 0, 0, "call has unsized argument"
		}
	}
	calleeBody, r := tryInstanceMir(tcx, cs.callee.Def)
	if r != "" {
		return 0, 0, r
	}
	if r := isInlineValidOnBody(calleeBody); r != "" {
		return 0, 0, r
	}
	if r := inl.checkCalleeMirBody(cs, calleeBody, calleeAttrs); r != "" {
		return 0, 0, r
	}
	calleeBody, ok := tryInstantiateMirBody(tcx, cs.callee, b.env, calleeBody)
	if !ok {
		return 0, 0, "implementation limitation -- could not normalize callee body"
	}
	// Normally not required, but trait normalization failures could
	// otherwise produce ill-typed MIR.
	if len(validateTypesOf(tcx, b.env, calleeBody, caller)) != 0 {
		return 0, 0, "implementation limitation -- callee body failed validation"
	}
	// Check call signature compatibility: trait normalization failures
	// could otherwise produce ill-typed MIR.
	if !subTypes(tcx, b.env, calleeBody.ReturnTy(), destTy) {
		return 0, 0, "implementation limitation -- return type mismatch"
	}
	if cs.fnSig.Abi() == ty.AbiRustCall {
		var selfArg, tupleArg *mir.Operand
		switch len(call.Args) {
		case 1:
			tupleArg = &call.Args[0].Node
		case 2:
			selfArg, tupleArg = &call.Args[0].Node, &call.Args[1].Node
		default:
			base.Bugf("mirxform: expected `rust-call` to have 1 or 2 args")
		}
		var argTys []*ty.Ty
		if selfArg != nil {
			argTys = append(argTys, mirutil.OperandTy(tcx, caller.LocalDecls, selfArg))
		}
		tupleTy := mirutil.OperandTy(tcx, caller.LocalDecls, tupleArg)
		if calleeBody.SpreadArg != mir.NoLocal {
			argTys = append(argTys, tupleTy)
		} else {
			if tupleTy.Kind() != ty.Tuple {
				base.Bugf("mirxform: closure arguments are not passed as a tuple")
			}
			argTys = append(argTys, tupleTy.TupleFields().Slice()...)
		}
		for i, input := range calleeBody.Args() {
			if i >= len(argTys) {
				break
			}
			if !subTypes(tcx, b.env, calleeBody.LocalDecls[input].Ty, argTys[i]) {
				return 0, 0, "implementation limitation"
			}
		}
	} else {
		for i, input := range calleeBody.Args() {
			if i >= len(call.Args) {
				break
			}
			argTy := mirutil.OperandTy(tcx, caller.LocalDecls, &call.Args[i].Node)
			if !subTypes(tcx, b.env, calleeBody.LocalDecls[input].Ty, argTy) {
				return 0, 0, "implementation limitation -- arg mismatch"
			}
		}
	}
	old := mir.BasicBlock(caller.BasicBlocks.Len())
	inlineCall(b, caller, cs, calleeBody)
	return old, mir.BasicBlock(caller.BasicBlocks.Len()), ""
}

// subTypes reports whether src is a subtype of dest (rustc
// util::sub_types). Without regions this is equality after
// normalization; opaque types are accepted, as in validation.
func subTypes(tcx *middle.Ctxt, env ty.TypingEnv, src, dest *ty.Ty) bool {
	if src == dest {
		return true
	}
	if src.HasOpaque() || dest.HasOpaque() {
		return true
	}
	s, ok1 := tcx.TryNormalizeErasingRegions(env, src)
	d, ok2 := tcx.TryNormalizeErasingRegions(env, dest)
	return ok1 && ok2 && s == d
}

// checkMirIsAvailable refuses callees without MIR and callees whose
// optimized MIR might need the caller's (a query cycle).
func checkMirIsAvailable(inl inliner, caller *mir.Body, callee ty.Instance) string {
	tcx := inl.base().tcx
	callerDef := caller.Source.DefId()
	calleeDef := callee.DefId()
	if calleeDef == callerDef {
		return "self-recursion"
	}
	switch callee.Def.Tag {
	case ty.InstItem:
		// Without MIR (not encoded, or an extern function) the inliner
		// cannot cause cycles on it.
		if !tcx.IsMirAvailable(calleeDef) {
			return "implementation limitation -- MIR unavailable"
		}
	case ty.InstIntrinsic, ty.InstLlvmIntrinsic, ty.InstVirtual:
		return "implementation limitation -- cannot inline intrinsic"
	case ty.InstDropGlue:
		// Drop shims of types with const params are built in the wrong
		// param env; wait until they are instantiated.
		if callee.Def.Ty != nil && callee.Def.Ty.Flags()&ty.HasCtParam != 0 {
			return "implementation limitation -- HACK for dropping polymorphic type"
		}
		return ""
	case ty.InstAsyncDropGlue, ty.InstAsyncDropGlueCtorShim:
		if callee.Def.Ty.StillFurtherSpecializable() {
			return "still needs substitution"
		}
		return ""
	case ty.InstFutureDropPollShim:
		if callee.Def.Ty.StillFurtherSpecializable() || callee.Def.Ty2.StillFurtherSpecializable() {
			return "still needs substitution"
		}
		return ""
	default:
		// Shim MIR is not optimized, so it cannot cause an immediate
		// cycle; later inlining rounds catch indirect ones.
		return ""
	}
	if tcx.IsCtor(calleeDef) {
		// Constructors always have MIR and cannot cause a query cycle.
		return ""
	}
	if calleeDef.Krate == callerDef.Krate && !tcx.IsLangItem(tcx.Parent(callerDef), middle.LangItemFnOnce) {
		// Avoid inlining a function known to call us.
		cyclic := tcx.MirCallgraphCyclic(callerDef)
		if cyclic == nil {
			return "call graph cycle detection bailed due to recursion limit"
		}
		if cyclic.Contains(calleeDef) {
			return "caller might be reachable from callee"
		}
	}
	// Functions of other crates: their MIR is optimized independently
	// of this crate, so no immediate cycle is possible.
	return ""
}

// checkCodegenAttributes refuses inlining based on codegen attributes
// alone.
func checkCodegenAttributes(inl inliner, cs *callSite, calleeAttrs *middle.CodegenFnAttrs) string {
	b := inl.base()
	tcx := b.tcx
	if calleeAttrs.Inline == middle.InlineNever {
		return "never inline attribute"
	}
	if calleeAttrs.Optimize == middle.OptimizeDoNotOptimize {
		return "has DoNotOptimize attribute"
	}
	if r := inl.checkCodegenAttributesExtra(calleeAttrs); r != "" {
		return r
	}
	// Reachability defines which functions may be inlined: others could
	// reference symbols that are not exported.
	isGeneric := cs.callee.Args.Len() > 0
	if !isGeneric && !tcx.CrossCrateInlinable(cs.callee.DefId()) {
		return "not exported"
	}
	callerAttrs := tcx.CodegenFnAttrs(b.def)
	// Moving a call into a body with different target features could
	// change the call's ABI.
	if len(calleeAttrs.TargetFeatures) != len(callerAttrs.TargetFeatures) {
		return "incompatible target features"
	}
	for i := range calleeAttrs.TargetFeatures {
		if calleeAttrs.TargetFeatures[i].Name != callerAttrs.TargetFeatures[i].Name {
			return "incompatible target features"
		}
	}
	return ""
}

// isInlineValidOnFn checks that def can be inlined at all (rustc
// check_inline::is_inline_valid_on_fn).
func isInlineValidOnFn(tcx *middle.Ctxt, def base.DefId) string {
	attrs := tcx.CodegenFnAttrs(def)
	if tcx.HasAttr(def, "rustc_no_mir_inline") {
		return "#[rustc_no_mir_inline]"
	}
	t := tcx.TypeOf(def)
	variadic := false
	switch t.Kind() {
	case ty.FnDef:
		variadic = tcx.FnSig(def).CVariadic()
	case ty.Closure:
		variadic = t.Args().AsClosure().Sig().CVariadic()
	}
	if variadic {
		return "C variadic"
	}
	if attrs.Has(middle.AttrCold) {
		return "cold"
	}
	// Intrinsics without fallback body cannot be inlined.
	if intr := tcx.Intrinsic(def); intr != nil && intr.MustBeOverridden {
		return "callee is an intrinsic without fallback body"
	}
	return ""
}

// isInlineValidOnBody rejects bodies with tail calls (rustc
// check_inline::is_inline_valid_on_body).
func isInlineValidOnBody(body *mir.Body) string {
	for i := range body.BasicBlocks.All() {
		if _, ok := body.Block(mir.BasicBlock(i)).Term().Kind.(*mir.TailCall); ok {
			return "can't inline functions with tail calls"
		}
	}
	return ""
}

// tryInstanceMir returns the MIR of instance k (rustc try_instance_mir).
func tryInstanceMir(tcx *middle.Ctxt, k ty.InstanceKind) (*mir.Body, string) {
	if (k.Tag == ty.InstDropGlue || k.Tag == ty.InstAsyncDropGlueCtorShim) && k.Ty != nil && k.Ty.Kind() == ty.Adt {
		args := k.Ty.Args()
		for _, f := range k.Ty.AdtDef().AllFields() {
			ft := tcx.TypeOfInstantiated(f.Did, args)
			if ft.HasParam() && ft.HasAliases() {
				return nil, "cannot build drop shim for polymorphic type"
			}
		}
	}
	return tcx.InstanceMir(k), ""
}

// tryInstantiateMirBody instantiates and normalizes a copy of the callee
// body for instance i, failing if normalization fails (rustc
// try_instantiate_mir_and_normalize_erasing_regions on a body).
func tryInstantiateMirBody(tcx *middle.Ctxt, i ty.Instance, env ty.TypingEnv, b *mir.Body) (*mir.Body, bool) {
	f := &tryNormalizingFolder{tcx: tcx, env: env, args: i.Args, instantiate: i.Def.HasPolymorphicMirBody()}
	out := mirutil.FoldBody(b, f)
	return out, !f.failed
}

// tryNormalizingFolder instantiates then normalizes, recording failure.
type tryNormalizingFolder struct {
	tcx         *middle.Ctxt
	env         ty.TypingEnv
	args        ty.GenericArgs
	instantiate bool
	failed      bool
}

func (f *tryNormalizingFolder) FoldTy(t *ty.Ty) *ty.Ty {
	if f.instantiate {
		t = ty.Instantiate(t, f.args)
	}
	r, ok := middle.TryNormalizeErasingRegionsOf(f.tcx, f.env, t)
	if !ok {
		f.failed = true
		return t
	}
	return r
}

func (f *tryNormalizingFolder) FoldConst(c *ty.Const) *ty.Const {
	if f.instantiate {
		c = ty.Instantiate(c, f.args)
	}
	r, ok := middle.TryNormalizeErasingRegionsOf(f.tcx, f.env, c)
	if !ok {
		f.failed = true
		return c
	}
	return r
}

// pushStmt appends s to block bb of body.
func pushStmt(body *mir.Body, bb mir.BasicBlock, s mir.Statement) {
	d := body.Block(bb)
	d.Statements = append(d.Statements, s)
}

// inlineCall splices the (instantiated) callee body into caller at cs.
func inlineCall(b *inlinerBase, caller *mir.Body, cs *callSite, callee *mir.Body) {
	tcx := b.tcx
	term := caller.Block(cs.block).Terminator
	call := term.Kind.(*mir.Call)

	returnBlock := mir.NoBlock
	if call.Target != mir.NoBlock {
		// A new block for the code after the call: the target may have
		// other predecessors.
		returnBlock = caller.BasicBlocks.Push(mir.BasicBlockData{
			Terminator: &mir.Terminator{SourceInfo: term.SourceInfo, Kind: &mir.Goto{Target: call.Target}},
			IsCleanup:  caller.Block(call.Target).IsCleanup,
		})
	}

	// For `a[*i] = f(i)` with `i: &mut usize`, duplicating `a[*i]` could
	// name two locations if f writes to i: borrow the destination
	// through a raw pointer (a reference could be invalidated by reading
	// the arguments, and is invalid for uninhabited types).
	dest := call.Destination
	if !dest.IsStableOffset() {
		rv := &mir.RawPtr{Kind: mir.RawPtrMut, Place: call.Destination}
		destTy := mirutil.RvalueTy(tcx, caller.LocalDecls, rv)
		temp := newCallTemp(caller, cs, destTy, returnBlock)
		pushStmt(caller, cs.block, mir.NewAssign(cs.sourceInfo, mir.PlaceFromLocal(temp), rv))
		dest = mir.PlaceFromLocal(temp).Deref()
	}

	// Always use a local for the destination: RETURN_PLACE may appear
	// where a full place is not allowed.
	remapDestination := false
	destLocal, isLocal := dest.AsLocal()
	if !isLocal {
		remapDestination = true
		destLocal = newCallTemp(caller, cs, mirutil.PlaceTyOf(tcx, caller.LocalDecls, call.Destination).Ty, returnBlock)
	}

	args := makeCallArgs(b, call.Args, cs, caller, callee, returnBlock)

	in := &integrator{
		args:          args,
		newLocals:     mir.Local(len(caller.LocalDecls)),
		newScopes:     mir.SourceScope(len(caller.SourceScopes)),
		newBlocks:     mir.BasicBlock(caller.BasicBlocks.Len()),
		destination:   destLocal,
		callsiteScope: caller.SourceScopes[cs.sourceInfo.Scope],
		callsite:      cs,
		cleanupBlock:  call.Unwind,
		returnBlock:   returnBlock,
		alwaysLive:    newUsedInStmtLocals(callee).locals,
	}
	// Map all locals, scopes and blocks to new ones (or existing ones in
	// a few special cases) in the caller.
	mir.WalkBodyMut(in, callee)

	// Locals without storage markers get storage for the call only.
	first, last := callee.VarsAndTemps()
	for l := first; l < last; l++ {
		if in.alwaysLive[l] {
			pushStmt(caller, cs.block, mir.NewStorageLive(cs.sourceInfo, in.mapLocal(l)))
		}
	}
	if returnBlock != mir.NoBlock {
		var pre []mir.Statement
		if remapDestination {
			pre = append(pre, mir.NewAssign(cs.sourceInfo, dest, &mir.Use{Operand: mir.MoveOf(mir.PlaceFromLocal(destLocal))}))
		}
		for l := last - 1; l >= first; l-- {
			if in.alwaysLive[l] {
				pre = append(pre, mir.NewStorageDead(cs.sourceInfo, in.mapLocal(l)))
			}
		}
		if len(pre) > 0 {
			d := caller.Block(returnBlock)
			d.Statements = append(pre, d.Statements...)
		}
	}

	// Insert the mapped parts of the callee body into the caller.
	caller.LocalDecls = append(caller.LocalDecls, callee.LocalDecls[first:]...)
	caller.SourceScopes = append(caller.SourceScopes, callee.SourceScopes...)
	// Only full debuginfo promises variable-level information.
	if optOr(int(crateMirOptions(tcx, b.def.Krate).InlineMirPreserveDebug), boolInt(tcx.Sess().Opts.DebugInfo == 2)) != 0 {
		caller.VarDebugInfo = append(caller.VarDebugInfo, callee.VarDebugInfo...)
	}
	caller.BasicBlocks.SetBlocks(append(caller.BasicBlocks.Mut(), callee.BasicBlocks.All()...))

	caller.Block(cs.block).Terminator = &mir.Terminator{
		SourceInfo: cs.sourceInfo,
		Kind:       &mir.Goto{Target: in.mapBlock(mir.StartBlock)},
	}

	// Copy the callee's required constants; instantiation may have
	// evaluated some, so filter again.
	for _, c := range callee.RequiredConsts {
		if c.Const.IsRequiredConst() {
			caller.RequiredConsts = append(caller.RequiredConsts, c)
		}
	}
	// The callee's required consts are now the caller's: replace the
	// callee in mentioned_items by its own mentioned items, sparing the
	// mono collector a visit of the callee. If it is not found it was
	// already inlined elsewhere in this body and its items taken.
	calleeItem := mir.MentionedItem{Kind: mir.MentionedFn, Ty: mirutil.OperandTy(tcx, caller.LocalDecls, &call.Func)}
	for i, it := range caller.MentionedItems {
		if it.Node == calleeItem {
			items := append(caller.MentionedItems[:i:i], caller.MentionedItems[i+1:]...)
			caller.MentionedItems = append(items, callee.MentionedItems...)
			break
		}
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// makeCallArgs returns the caller locals holding the callee's arguments.
// For "rust-call" callees without a spread argument the tuple is
// unpacked: `[closure_ref, tuple_tmp]` becomes `[closure_ref, tmp0,
// tmp1, ...]` with `tmpN = move tuple_tmp.N`, so callee arguments map
// directly to caller locals.
func makeCallArgs(b *inlinerBase, args []mir.Spanned[mir.Operand], cs *callSite, caller, callee *mir.Body, returnBlock mir.BasicBlock) []mir.Local {
	if cs.fnSig.Abi() == ty.AbiRustCall && callee.SpreadArg == mir.NoLocal {
		if len(args) != 2 {
			base.Bugf("mirxform: rust-call inlining expects 2 args, got %d", len(args))
		}
		self := createTempIfNecessary(b, args[0].Node, cs, caller, returnBlock)
		tuple := createTempIfNecessary(b, args[1].Node, cs, caller, returnBlock)
		tupleTy := caller.LocalDecls[tuple].Ty
		if tupleTy.Kind() != ty.Tuple {
			base.Bugf("mirxform: closure arguments are not passed as a tuple")
		}
		out := []mir.Local{self}
		for i, t := range tupleTy.TupleFields().Slice() {
			field := mir.MoveOf(mir.NewPlace(tuple, mir.FieldElem(mir.FieldIdx(i), t)))
			out = append(out, createTempIfNecessary(b, field, cs, caller, returnBlock))
		}
		return out
	}
	out := make([]mir.Local, len(args))
	for i := range args {
		out[i] = createTempIfNecessary(b, args[i].Node, cs, caller, returnBlock)
	}
	return out
}

// createTempIfNecessary returns arg's local if it is a moved temporary,
// else a fresh temporary assigned arg.
func createTempIfNecessary(b *inlinerBase, arg mir.Operand, cs *callSite, caller *mir.Body, returnBlock mir.BasicBlock) mir.Local {
	if arg.Kind == mir.OpMove {
		if l, ok := arg.Place.AsLocal(); ok && caller.LocalKind(l) == mir.LocalTemp {
			return l
		}
	}
	argTy := mirutil.OperandTy(b.tcx, caller.LocalDecls, &arg)
	l := newCallTemp(caller, cs, argTy, returnBlock)
	pushStmt(caller, cs.block, mir.NewAssign(cs.sourceInfo, mir.PlaceFromLocal(l), &mir.Use{Operand: arg}))
	return l
}

// newCallTemp adds a temporary live for the duration of the call.
func newCallTemp(caller *mir.Body, cs *callSite, t *ty.Ty, returnBlock mir.BasicBlock) mir.Local {
	l := mir.Local(len(caller.LocalDecls))
	caller.LocalDecls = append(caller.LocalDecls, mir.NewLocalDecl(t, cs.sourceInfo.Span))
	pushStmt(caller, cs.block, mir.NewStorageLive(cs.sourceInfo, l))
	if returnBlock != mir.NoBlock {
		d := caller.Block(returnBlock)
		d.Statements = append([]mir.Statement{mir.NewStorageDead(cs.sourceInfo, l)}, d.Statements...)
	}
	return l
}

// integrator rewrites the callee body for its place in the caller:
// locals, scopes and blocks are renumbered, returns jump to the return
// block and unwinding continues at the call's cleanup.
type integrator struct {
	mir.MutVisitorBase
	args          []mir.Local
	newLocals     mir.Local
	newScopes     mir.SourceScope
	newBlocks     mir.BasicBlock
	destination   mir.Local
	callsiteScope mir.SourceScopeData
	callsite      *callSite
	cleanupBlock  mir.UnwindAction
	inCleanup     bool
	returnBlock   mir.BasicBlock
	// alwaysLive are the callee locals used without storage markers.
	alwaysLive []bool
}

func (in *integrator) mapLocal(l mir.Local) mir.Local {
	if l == mir.ReturnPlace {
		return in.destination
	}
	idx := int(l) - 1
	if idx < len(in.args) {
		return in.args[idx]
	}
	return in.newLocals + mir.Local(idx-len(in.args))
}

func (in *integrator) mapScope(s mir.SourceScope) mir.SourceScope { return in.newScopes + s }

func (in *integrator) mapBlock(bb mir.BasicBlock) mir.BasicBlock { return in.newBlocks + bb }

func (in *integrator) mapUnwind(u mir.UnwindAction) mir.UnwindAction {
	if in.inCleanup {
		switch u.Kind {
		case mir.UnwindCleanup, mir.UnwindContinue:
			base.Bugf("mirxform: cleanup on cleanup block")
		}
		return u
	}
	switch u.Kind {
	case mir.UnwindCleanup:
		return mir.UnwindActionCleanup(in.mapBlock(u.Block))
	case mir.UnwindContinue:
		// Unwind to the original call's cleanup.
		return in.cleanupBlock
	}
	return u
}

func (in *integrator) VisitLocal(l *mir.Local, _ mir.PlaceContext, _ mir.Location) {
	*l = in.mapLocal(*l)
}

func (in *integrator) VisitSourceScopeData(d *mir.SourceScopeData) {
	mir.SuperSourceScopeDataMut(in, d)
	if d.ParentScope == mir.NoSourceScope {
		// Attach the outermost callee scope to the callsite scope, via
		// both parent chains, and mark it inlined.
		d.ParentScope = in.callsite.sourceInfo.Scope
		if d.InlinedParentScope != mir.NoSourceScope {
			base.Bugf("mirxform: outermost callee scope has an inlined parent")
		}
		if in.callsiteScope.Inlined != nil {
			d.InlinedParentScope = in.callsite.sourceInfo.Scope
		} else {
			d.InlinedParentScope = in.callsiteScope.InlinedParentScope
		}
		if d.Inlined != nil {
			base.Bugf("mirxform: outermost callee scope is already inlined")
		}
		d.Inlined = &mir.InlinedCall{Instance: in.callsite.callee, CallSite: in.callsite.sourceInfo.Span}
	} else if d.InlinedParentScope == mir.NoSourceScope {
		// Make the scope with Inlined set above easy to find.
		d.InlinedParentScope = in.mapScope(mir.OutermostSourceScope)
	}
}

func (in *integrator) VisitSourceScope(s *mir.SourceScope) { *s = in.mapScope(*s) }

func (in *integrator) VisitBasicBlockData(bb mir.BasicBlock, d *mir.BasicBlockData) {
	in.inCleanup = d.IsCleanup
	mir.SuperBasicBlockDataMut(in, bb, d)
	in.inCleanup = false
}

func (in *integrator) VisitStatement(s *mir.Statement, loc mir.Location) {
	if s.Kind == mir.StmtStorageLive || s.Kind == mir.StmtStorageDead {
		in.alwaysLive[s.Local] = false
	}
	mir.SuperStatementMut(in, s, loc)
}

func (in *integrator) VisitTerminator(t *mir.Terminator, loc mir.Location) {
	// The implicit `_0` read of `return` is not mapped: returns are
	// replaced below.
	if _, ok := t.Kind.(*mir.Return); ok {
		in.VisitSourceInfo(&t.SourceInfo)
	} else {
		mir.SuperTerminatorMut(in, t, loc)
	}
	switch k := t.Kind.(type) {
	case *mir.CoroutineDrop, *mir.Yield:
		base.Bugf("mirxform: inlining a coroutine terminator")
	case *mir.Goto:
		k.Target = in.mapBlock(k.Target)
	case *mir.SwitchInt:
		for i := range k.Targets.Targets {
			k.Targets.Targets[i] = in.mapBlock(k.Targets.Targets[i])
		}
	case *mir.Drop:
		k.Target = in.mapBlock(k.Target)
		k.Unwind = in.mapUnwind(k.Unwind)
		if k.Drop != mir.NoBlock {
			k.Drop = in.mapBlock(k.Drop)
		}
	case *mir.TailCall:
		base.Bugf("mirxform: inlining a body with tail calls")
	case *mir.Call:
		if k.Target != mir.NoBlock {
			k.Target = in.mapBlock(k.Target)
		}
		k.Unwind = in.mapUnwind(k.Unwind)
	case *mir.Assert:
		k.Target = in.mapBlock(k.Target)
		k.Unwind = in.mapUnwind(k.Unwind)
	case *mir.Return:
		if in.returnBlock != mir.NoBlock {
			t.Kind = &mir.Goto{Target: in.returnBlock}
		} else {
			t.Kind = &mir.Unreachable{}
		}
	case *mir.UnwindResume:
		switch in.cleanupBlock.Kind {
		case mir.UnwindCleanup:
			t.Kind = &mir.Goto{Target: in.cleanupBlock.Block}
		case mir.UnwindContinue:
		case mir.UnwindUnreachable:
			t.Kind = &mir.Unreachable{}
		case mir.UnwindTerminateAction:
			t.Kind = &mir.UnwindTerminate{Reason: in.cleanupBlock.Reason}
		}
	case *mir.UnwindTerminate, *mir.Unreachable:
	case *mir.InlineAsm:
		for i := range k.Targets {
			k.Targets[i] = in.mapBlock(k.Targets[i])
		}
		k.Unwind = in.mapUnwind(k.Unwind)
	}
}

// bodyIsForwarder reports whether body only calls another function and
// returns.
func bodyIsForwarder(body *mir.Body) bool {
	call, ok := body.Block(mir.StartBlock).Term().Kind.(*mir.Call)
	if !ok {
		return false
	}
	if call.Target != mir.NoBlock {
		if _, ok := body.Block(call.Target).Term().Kind.(*mir.Return); !ok {
			return false
		}
	}
	maxBlocks := 4
	switch {
	case !body.IsPolymorphic:
		maxBlocks = 2
	case call.Target == mir.NoBlock:
		maxBlocks = 3
	}
	n := body.BasicBlocks.Len()
	if n > maxBlocks {
		return false
	}
	for i := 1; i < n; i++ {
		switch body.Block(mir.BasicBlock(i)).Term().Kind.(type) {
		case *mir.Return, *mir.Drop, *mir.UnwindResume, *mir.UnwindTerminate:
		default:
			return false
		}
	}
	return true
}
