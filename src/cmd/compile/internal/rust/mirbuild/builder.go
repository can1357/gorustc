package mirbuild

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/thir"
	"cmd/compile/internal/rust/ty"
)

// Builder is the state of building the MIR of one body (rustc Builder).
type Builder struct {
	// s is the reused scratch state; see arena.go.
	s *scratch

	tcx             *middle.Ctxt
	thir            *thir.Thir
	regionScopeTree *middle.ScopeTree
	typingEnv       ty.TypingEnv

	def           base.DefId
	checkOverflow bool
	fnSpan        base.Span
	argCount      int
	coroutine     *mir.CoroutineInfo

	cfg          cfg
	scopes       scopes
	blockContext blockContext

	sourceScopes []mir.SourceScopeData
	// sourceScopeLintRoots is each source scope's lint root (rustc
	// SourceScopeLocalData::lint_root).
	sourceScopeLintRoots []hir.HirId
	sourceScope          mir.SourceScope
	// hirId is the body owner's HirId.
	hirId hir.HirId
	// lintLevelRootsCache marks the nodes known to have no lint attribute
	// on their path to hirId (rustc lint_level_roots_cache).
	lintLevelRootsCache []bool

	guardContext []guardFrame

	// fixedTemps are temporaries with fixed indexes, so that if-let guards
	// on arms with an or-pattern are only created once.
	fixedTemps      map[thir.ExprId]mir.Local
	fixedTempsScope optScope

	varIndices map[thir.LocalVarId]localsForNode
	localDecls []mir.LocalDecl
	upvars     captureMap
	unitTemp   mir.Place
	hasUnit    bool

	varDebugInfo []mir.VarDebugInfo
}

// optScope is an Option<region::Scope>.
type optScope struct {
	s  thir.Scope
	ok bool
}

func someScope(s thir.Scope) optScope { return optScope{s, true} }

// tempLifetime is rustc's TempLifetime minus the lint-only
// backwards_incompatible scope: the scope temporaries are dropped in,
// absent for temporaries extended to 'static.
type tempLifetime struct {
	scope thir.Scope
	ok    bool
}

// needsTemporary says whether an operand may be used after other operands
// are evaluated (rustc NeedsTemporary).
type needsTemporary uint8

const (
	needsTemporaryNo needsTemporary = iota
	needsTemporaryMaybe
)

// lintLevel is rustc's LintLevel. THIR carries no lint attributes, so
// explicit levels never open a new source scope (see in_scope).
type lintLevel struct {
	explicit bool
	hirId    hir.HirId
}

var inherited = lintLevel{}

func explicitLint(id hir.HirId) lintLevel { return lintLevel{true, id} }

// blockFrameKind is the variant of a blockFrame.
type blockFrameKind uint8

const (
	frameStatement blockFrameKind = iota
	frameTailExpr
	frameSubExpr
)

// blockFrame is rustc's BlockFrame.
type blockFrame struct {
	kind blockFrameKind
	// ignores: Statement's ignores_expr_result / TailExpr's
	// tail_result_is_ignored.
	ignores bool
	span    base.Span
}

// blockContext is rustc's BlockContext.
type blockContext []blockFrame

func (c *blockContext) push(f blockFrame) { *c = append(*c, f) }

func (c *blockContext) pop() blockFrame {
	s := *c
	if len(s) == 0 {
		base.Bugf("mirbuild: block context underflow")
	}
	f := s[len(s)-1]
	*c = s[:len(s)-1]
	return f
}

// currentlyInBlockTail returns the innermost block-tail frame with no
// intervening statement frame.
func (c blockContext) currentlyInBlockTail() (blockFrame, bool) {
	for i := len(c) - 1; i >= 0; i-- {
		switch c[i].kind {
		case frameSubExpr:
			continue
		case frameStatement:
			return blockFrame{}, false
		}
		return c[i], true
	}
	return blockFrame{}, false
}

// currentlyIgnoresTailResults reports whether the topmost frame discards a
// block tail result.
func (c blockContext) currentlyIgnoresTailResults() bool {
	if len(c) == 0 {
		return false
	}
	f := c[len(c)-1]
	if f.kind == frameSubExpr {
		return false
	}
	return f.ignores
}

// localsForNode is rustc's LocalsForNode: one local, or for bindings
// used in a match guard, the arm-body local and the guard's reference.
type localsForNode struct {
	one         bool
	local       mir.Local // One, or ForGuard's for_arm_body
	refForGuard mir.Local
}

// forGuard is rustc's ForGuard.
type forGuard uint8

const (
	refWithinGuard forGuard = iota
	outsideGuard
)

func (l localsForNode) localId(fg forGuard) mir.Local {
	switch {
	case l.one && fg == outsideGuard:
		return l.local
	case !l.one && fg == refWithinGuard:
		return l.refForGuard
	case !l.one && fg == outsideGuard:
		return l.local
	}
	base.Bugf("mirbuild: anything with one local should never be within a guard")
	return 0
}

// guardFrame is rustc's GuardFrame: the variables bound by the patterns of
// the arm whose guard is being built.
type guardFrame struct {
	locals []thir.LocalVarId
}

// capture is one captured place of the closure being built.
type capture struct {
	varLocalId    hir.ItemLocalId
	capturedPlace *ty.CapturedPlace
	usePlace      mir.Place
	mutability    ty.Mutability
}

// captureMap is rustc's SortedIndexMultiMap of captures keyed by the root
// variable's ItemLocalId; indexes are field indexes of the upvar tuple.
type captureMap []capture

func (b *Builder) isBoundVarInGuard(id thir.LocalVarId) bool {
	for i := range b.guardContext {
		for _, l := range b.guardContext[i].locals {
			if l == id {
				return true
			}
		}
	}
	return false
}

func (b *Builder) varLocalId(id thir.LocalVarId, fg forGuard) mir.Local {
	l, ok := b.varIndices[id]
	if !ok {
		base.Bugf("mirbuild: no local for variable %v", id)
	}
	return l.localId(fg)
}

func newBuilder(tcx *middle.Ctxt, th *thir.Thir, st *middle.ScopeTree, def base.DefId, span base.Span, argCount int, returnTy *ty.Ty, returnSpan base.Span, coroutine *mir.CoroutineInfo) *Builder {
	checkOverflow := tcx.HasAttr(def, "rustc_inherit_overflow_checks") || tcx.Crate(def.Krate).OverflowChecks
	switch tcx.BodyOwnerKind(def) {
	case hir.BodyOwnerConst, hir.BodyOwnerInlineConst, hir.BodyOwnerStatic, hir.BodyOwnerStaticMut:
		checkOverflow = true
	}
	sc := scratchPool.Get().(*scratch)
	sc.scopes.reset()
	sc.letScopes = sc.letScopes[:0]
	sc.cands.reset()
	sc.candPtrs.reset()
	sc.branches.reset()
	sc.interPats.reset()
	sc.opBuf, sc.hasBuf = sc.opBuf[:0], sc.hasBuf[:0]
	clear(sc.varIndices)
	if sc.varIndices == nil {
		sc.varIndices = make(map[thir.LocalVarId]localsForNode)
	}
	clear(sc.fixedTemps)
	clear(sc.needDrop)
	clear(sc.isCopy)
	b := &sc.b
	*b = Builder{
		s:               sc,
		tcx:             tcx,
		thir:            th,
		regionScopeTree: st,
		typingEnv:       tcx.TypingEnvNonBodyAnalysis(def),
		def:             def,
		checkOverflow:   checkOverflow,
		fnSpan:          span,
		argCount:        argCount,
		coroutine:       coroutine,
		cfg:             cfg{a: &sc.arena, blocks: sc.cfg.blocks[:0], stmts: sc.cfg.stmts[:0], dropBlocks: sc.cfg.dropBlocks, dropNeeds: sc.cfg.dropNeeds, dropIdxs: sc.cfg.dropIdxs},
		scopes:          sc.scopes,
		blockContext:    sc.ctx[:0],
		guardContext:    sc.guard[:0],
		varIndices:      sc.varIndices,
		fixedTemps:      sc.fixedTemps,
		localDecls:      append(sc.locals[:0], mir.NewLocalDecl(returnTy, returnSpan)),
		sourceScopes:    sc.srcScopes[:0],
		varDebugInfo:    sc.debug[:0],

		sourceScopeLintRoots: sc.lintRoots[:0],
		lintLevelRootsCache:  sc.lintCache[:0],
	}
	b.hirId = tcx.LocalDefIdToHirId(def)
	b.cfg.startNewBlock()
	b.sourceScopes = append(b.sourceScopes, mir.SourceScopeData{
		Span: span, ParentScope: mir.NoSourceScope, InlinedParentScope: mir.NoSourceScope,
	})
	b.sourceScopeLintRoots = append(b.sourceScopeLintRoots, b.hirId)
	return b
}

// finish moves the result into exact-size arrays and returns the scratch
// state to the pool.
func (b *Builder) finish() *mir.Body {
	a := b.cfg.a
	blocks := b.cfg.finishBlocks(b.def)
	locals := a.locals.copyOf(b.localDecls)
	scopes := a.scopes.copyOf(b.sourceScopes)
	debug := a.debugInfo.copyOf(b.varDebugInfo)
	body := mir.NewBody(mir.ItemSource(b.def), blocks, scopes, locals, b.argCount, debug, b.fnSpan, b.coroutine)

	sc := b.s
	clear(b.cfg.stmts)
	sc.cfg = b.cfg
	sc.cfg.a = nil
	sc.scopes = b.scopes
	sc.ctx, sc.guard = b.blockContext[:0], b.guardContext[:0]
	sc.varIndices, sc.fixedTemps = b.varIndices, b.fixedTemps
	sc.locals, sc.srcScopes, sc.debug = b.localDecls[:0], b.sourceScopes[:0], b.varDebugInfo[:0]
	sc.lintRoots, sc.lintCache = b.sourceScopeLintRoots[:0], b.lintLevelRootsCache[:0]
	*b = Builder{}
	scratchPool.Put(sc)
	return body
}

// buildMir is rustc's build_mir_inner_impl.
func buildMir(tcx *middle.Ctxt, def base.DefId) *mir.Body {
	switch tcx.DefKind(def) {
	case base.DefCtor:
		base.Unsupportedf(tcx.DefSpan(def), "mirbuild: constructor bodies are shims (build_adt_ctor), not built from THIR")
	}
	return buildMirFromThir(tcx, def, tcx.ThirBody(def))
}

// buildMirFromThir builds def's MIR from its THIR.
func buildMirFromThir(tcx *middle.Ctxt, def base.DefId, tb middle.ThirBody) *mir.Body {
	switch tb.Thir.BodyType.Kind {
	case thir.BodyFn:
		return constructFn(tcx, def, tb.Thir, tb.ScopeTree, tb.Expr, tb.Thir.BodyType.Sig)
	}
	return constructConst(tcx, def, tb.Thir, tb.ScopeTree, tb.Expr, tb.Thir.BodyType.Ty)
}

// constructFn builds the MIR of a fn or closure (rustc construct_fn).
func constructFn(tcx *middle.Ctxt, def base.DefId, th *thir.Thir, st *middle.ScopeTree, expr thir.ExprId, sig *ty.FnSig) *mir.Body {
	span := tcx.DefSpan(def)
	abi := sig.Abi()
	if tcx.DefKind(def) == base.DefClosure {
		abi = ty.AbiRust
	}
	var coroutine *mir.CoroutineInfo
	if t := tcx.TypeOf(def); t.Kind() == ty.Coroutine {
		ca := ty.CoroutineArgs{Args: t.Args()}
		coroutine = &mir.CoroutineInfo{YieldTy: ca.YieldTy(), ResumeTy: ca.ResumeTy(), CoroutineKind: tcx.CoroutineKind(def)}
	}
	b := newBuilder(tcx, th, st, def, span, len(th.Params), sig.Output(), span, coroutine)

	body := tcx.HirBodyOwnedBy(def)
	bodyLocal := body.Value.HirId.Local
	callSiteScope := thir.MakeScope(bodyLocal, thir.ScopeCallSite)
	argScope := thir.MakeScope(bodyLocal, thir.ScopeArguments)
	si := b.sourceInfo(span)
	b.inScope(callSiteScope, si, inherited, func() mir.BasicBlock {
		fnEnd := base.Span{Lo: span.Hi, Hi: span.Hi, Ctxt: span.Ctxt}
		returnBlock := b.inBreakableScope(mir.NoBlock, mir.ReturnPlaceP, fnEnd, func() (mir.BasicBlock, bool) {
			return b.inScope(argScope, si, inherited, func() mir.BasicBlock {
				return b.argsAndBody(mir.StartBlock, argScope, expr)
			}), true
		})
		b.cfg.terminate(returnBlock, b.sourceInfo(fnEnd), &mir.Return{})
		b.buildDropTrees()
		return returnBlock
	})
	out := b.finish()
	if abi == ty.AbiRustCall {
		out.SpreadArg = mir.Local(len(th.Params))
	}
	return out
}

// constructConst builds the MIR of a const, static, anonymous/inline const
// or global_asm (rustc construct_const).
func constructConst(tcx *middle.Ctxt, def base.DefId, th *thir.Thir, st *middle.ScopeTree, expr thir.ExprId, constTy *ty.Ty) *mir.Body {
	span := tcx.DefSpan(def)
	b := newBuilder(tcx, th, st, def, span, 0, constTy, span, nil)
	block := b.exprIntoDest(mir.ReturnPlaceP, mir.StartBlock, expr)
	b.cfg.terminate(block, b.sourceInfo(span), &mir.Return{})
	b.buildDropTrees()
	return b.finish()
}

// insertUpvarArg records the captures of the closure being built and their
// debuginfo (rustc insert_upvar_arg).
func (b *Builder) insertUpvarArg() {
	if len(b.localDecls) <= 1 {
		return
	}
	closureTy := b.localDecls[1].Ty
	env := mir.PlaceFromLocal(1)
	if closureTy.Kind() == ty.Ref {
		env = env.Deref()
		closureTy = closureTy.Elem()
	}
	switch closureTy.Kind() {
	case ty.Closure, ty.Coroutine, ty.CoroutineClosure:
	default:
		return
	}
	captureTys := ty.UpvarArgsOf(closureTy).UpvarTys()
	captures := b.tcx.ClosureCaptures(b.def)
	if len(captures) != len(captureTys) {
		base.Bugf("mirbuild: %d captures but %d upvar types", len(captures), len(captureTys))
	}
	b.upvars = make(captureMap, len(captures))
	for i, cp := range captures {
		if cp.Place.Base.Kind != ty.PlaceUpvar {
			base.Bugf("mirbuild: expected an upvar")
		}
		varId := cp.Place.Base.Upvar.VarPath.HirId
		usePlace := env.ProjectDeeper(mir.FieldElem(mir.FieldIdx(i), captureTys[i]))
		if cp.Info.CaptureKind.Kind == ty.CaptureByRef {
			usePlace = usePlace.Deref()
		}
		b.varDebugInfo = append(b.varDebugInfo, mir.VarDebugInfo{
			Name:       cp.ToSymbol(),
			SourceInfo: mir.OutermostSourceInfo(cp.VarIdent.Span),
			Place:      usePlace,
		})
		b.upvars[i] = capture{varLocalId: varId.Local, capturedPlace: cp, usePlace: usePlace, mutability: cp.Mutability}
	}
}

// argsAndBody declares the arguments, binds their patterns and builds the
// body (rustc args_and_body).
func (b *Builder) argsAndBody(block mir.BasicBlock, argScope thir.Scope, exprId thir.ExprId) mir.BasicBlock {
	exprSpan := b.thir.Expr(exprId).Span
	params := b.thir.Params
	for i := range params {
		p := &params[i]
		span := b.fnSpan
		if p.Pat != nil {
			span = p.Pat.Span
		}
		si := mir.OutermostSourceInfo(span)
		decl := mir.NewLocalDecl(p.Ty, span)
		decl.SourceInfo = si
		b.localDecls = append(b.localDecls, decl)
		argLocal := mir.Local(len(b.localDecls) - 1)
		if p.Pat != nil {
			if name, ok := p.Pat.SimpleIdent(); ok {
				b.varDebugInfo = append(b.varDebugInfo, mir.VarDebugInfo{
					Name: name, SourceInfo: si, Place: mir.PlaceFromLocal(argLocal), ArgumentIndex: uint16(i + 1),
				})
			}
		}
	}

	b.insertUpvarArg()

	scope := mir.NoSourceScope
	for i := range params {
		p := &params[i]
		local := mir.Local(i + 1)
		place := mir.PlaceFromLocal(local)
		dropSpan := exprSpan
		if p.Pat != nil {
			dropSpan = p.Pat.Span
		}
		b.scheduleDropValue(dropSpan, argScope, local)
		if p.Pat == nil {
			continue
		}
		originalSourceScope := b.sourceScope
		span := p.Pat.Span
		if p.HirId.IsValid() {
			// rustc set_correct_source_scope_for_arg.
			b.maybeNewSourceScope(span, p.HirId, b.sourceScopeLintRoots[originalSourceScope])
		}
		if bnd, ok := p.Pat.Kind.(*thir.PatBinding); ok && !bnd.Mode.ByRef.Yes && bnd.Subpattern == nil {
			d := &b.localDecls[local]
			d.Mutability = mutabilityOf(bnd.Mode.Mut)
			d.SourceInfo.Scope = b.sourceScope
			d.Info = mir.LocalInfo{Kind: mir.LocalUser, Binding: mir.BindingVar, Span: span}
			if p.SelfKind != hir.ImplicitSelfNone {
				d.Info.Binding = mir.BindingImplicitSelf
			}
			b.varIndices[bnd.Var] = localsForNode{one: true, local: local}
		} else {
			scope = b.declareBindings(scope, exprSpan, p.Pat, 0, false)
			_ = place
			block = b.placeIntoPattern(block, p.Pat, placeBuilderFromLocal(local), false)
		}
		b.sourceScope = originalSourceScope
	}
	if scope != mir.NoSourceScope {
		b.sourceScope = scope
	}

	if in := b.tcx.Intrinsic(b.def); in != nil && in.MustBeOverridden {
		b.cfg.terminate(block, b.sourceInfo(base.Span{}), &mir.Unreachable{})
		return b.cfg.startNewBlock()
	}
	return b.exprIntoDest(mir.ReturnPlaceP, block, exprId)
}

func mutabilityOf(m hir.Mutability) ty.Mutability {
	if m == hir.Mut {
		return ty.Mut
	}
	return ty.Immut
}

// getUnitTemp returns the shared `()` temporary used as the destination
// of loop bodies.
func (b *Builder) getUnitTemp() mir.Place {
	if !b.hasUnit {
		b.unitTemp = b.temp(ty.Types.Unit, b.fnSpan)
		b.hasUnit = true
	}
	return b.unitTemp
}
