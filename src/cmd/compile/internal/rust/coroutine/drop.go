package coroutine

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/dataflow"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/mirxform"
	"cmd/compile/internal/rust/ty"
)

// placeTy returns the type of place p of body.
func placeTy(tcx *middle.Ctxt, body *mir.Body, p mir.Place) *ty.Ty {
	return mirutil.PlaceTyOf(tcx, body.LocalDecls, p).Ty
}

// hasAsyncDrops reports whether the body yields on a path reachable from
// the drop target of a Yield: drop elaboration expanded async drops into
// such yield loops (rustc has_async_drops).
func hasAsyncDrops(body *mir.Body) bool {
	found := false
	dropline := dataflow.NewDenseBitSet[mir.BasicBlock](body.BasicBlocks.Len())
	for _, bb := range body.BasicBlocks.ReversePostorder() {
		d := body.Block(bb)
		// Cleanup edges are not async drops.
		if d.IsCleanup {
			continue
		}
		if y, ok := d.Term().Kind.(*mir.Yield); ok {
			if dropline.Contains(bb) {
				found = true
			}
			if y.Drop != mir.NoBlock {
				dropline.Insert(y.Drop)
			}
		}
		if dropline.Contains(bb) {
			for _, s := range mir.Successors(d.Term()) {
				dropline.Insert(s)
			}
		}
	}
	return found
}

// elaborateCoroutineDrops expands every `drop(_1)` of the coroutine
// argument into the drop ladder of its upvars (rustc
// elaborate_coroutine_drops). The drop of an unresumed coroutine inserted
// by insertCleanDrop is one of them.
func elaborateCoroutineDrops(tcx *middle.Ctxt, body *mir.Body) {
	env := bodyTypingEnv(tcx, body)
	patch := mir.NewMirPatch(body)
	for i, bd := range body.BasicBlocks.All() {
		drop, ok := bd.Term().Kind.(*mir.Drop)
		if !ok {
			continue
		}
		if l, ok := drop.Place.AsLocal(); !ok || l != selfArg {
			continue
		}
		if drop.Drop != mir.NoBlock {
			base.Unsupportedf(bd.Term().SourceInfo.Span, "coroutine transform: async drop of the coroutine argument")
		}
		var unwind mirxform.DropUnwind
		if bd.IsCleanup {
			unwind.InCleanup = true
		} else {
			switch drop.Unwind.Kind {
			case mir.UnwindCleanup:
				unwind.To = drop.Unwind.Block
			case mir.UnwindContinue:
				unwind.To = patch.ResumeBlock()
			case mir.UnwindUnreachable:
				unwind.To = patch.UnreachableCleanupBlock()
			case mir.UnwindTerminateAction:
				unwind.To = patch.TerminateBlock(drop.Unwind.Reason)
			}
		}
		mirxform.ElaborateDropInShim(tcx, body, env, patch, bd.Term().SourceInfo, mir.PlaceFromLocal(selfArg), drop.Target, unwind, mir.BasicBlock(i))
	}
	patch.Apply(body)
}

// insertCleanDrop adds the block dropping an unresumed coroutine (only
// its upvars exist) and returns it (rustc insert_clean_drop).
func insertCleanDrop(tcx *middle.Ctxt, body *mir.Body, hasAsync bool) mir.BasicBlock {
	var ret mir.BasicBlock
	if hasAsync {
		ret = insertPollReadyBlock(tcx, body)
	} else {
		ret = insertTermBlock(body, &mir.Return{})
	}
	return insertTermBlock(body, &mir.Drop{
		Place:  mir.PlaceFromLocal(selfArg),
		Target: ret,
		Unwind: mir.UnwindActionContinue,
		Drop:   mir.NoBlock,
	})
}

// createCoroutineDropShim builds the drop glue of the coroutine from the
// transformed body: a switch on the state to the drop path of each
// suspension point (rustc create_coroutine_drop_shim).
func createCoroutineDropShim(tcx *middle.Ctxt, v *transformVisitor, coroutineTy *ty.Ty, src *mir.Body, dropClean mir.BasicBlock) *mir.Body {
	body := src.Clone()
	// The drop shim is not a coroutine body.
	body.Coroutine = nil
	// drop_glue has no resume argument.
	body.ArgCount = 1

	si := mir.OutermostSourceInfo(body.Span)
	cases := createCases(body, v, opDrop)
	cases = insertCase(cases, 0, switchCase{int(mir.CoroutineUnresumed), dropClean})

	// The returned and poisoned states fall through to the default case,
	// which returns.
	defaultBlock := insertTermBlock(body, &mir.Return{})
	insertSwitch(body, cases, v, defaultBlock)

	blocks := body.BasicBlocks.Mut()
	for i := range blocks {
		if _, ok := blocks[i].Term().Kind.(*mir.CoroutineDrop); ok {
			blocks[i].Term().Kind = &mir.Return{}
		}
	}

	// Replace the return place and initialize it once for all paths.
	body.LocalDecls[mir.ReturnPlace] = mir.LocalDecl{Mutability: ty.Mut, Ty: ty.Types.Unit, SourceInfo: si}
	entry := &blocks[mir.StartBlock]
	entry.Statements = append(entry.Statements, mir.NewAssign(si, mir.ReturnPlaceP, &mir.Use{Operand: mir.ZeroSizedConstant(ty.Types.Unit, si.Span)}))

	makeCoroutineStateArgumentIndirect(body)

	// Remove the resume part of the function, now unreachable.
	mirxform.RemoveDeadBlocks(body)
	mirxform.DerefFinder(tcx, body, false)

	dropGlue := tcx.RequireLangItem(middle.LangItemDropGlue, body.Span)
	body.Source = mir.MirSource{Instance: ty.InstanceKind{Tag: ty.InstDropGlue, Def: dropGlue, Ty: coroutineTy}}
	// The pass manager does not update the phase of the drop shim.
	body.Phase = mir.PhaseRuntimeInitial
	return body
}

// createCoroutineDropShimAsync builds the async drop of a coroutine with
// async drops in its drop paths (rustc create_coroutine_drop_shim_async).
func createCoroutineDropShimAsync(tcx *middle.Ctxt, v *transformVisitor, src *mir.Body, dropClean mir.BasicBlock, canUnw bool) *mir.Body {
	body := src.Clone()
	body.Coroutine = nil
	mir.WalkBodyMut(&fixReturnPendingVisitor{tcx: tcx}, body)

	// Poison the coroutine when it unwinds.
	if canUnw {
		generatePoisonBlockAndRedirectUnwindsThere(body)
	}
	si := mir.OutermostSourceInfo(body.Span)
	cases := createCases(body, v, opAsyncDrop)
	cases = insertCase(cases, 0, switchCase{int(mir.CoroutineUnresumed), dropClean})
	if canUnw {
		cases = insertCase(cases, 1, switchCase{int(mir.CoroutinePoisoned),
			insertPanicBlock(body, &mir.AssertKind{Kind: mir.AssertResumedAfterPanic, Coroutine: v.kind})})
	}

	// Async drop of a returned coroutine has nothing to do.
	defaultBlock := insertPollReadyBlock(tcx, body)
	insertSwitch(body, cases, v, defaultBlock)

	blocks := body.BasicBlocks.Mut()
	for i := range blocks {
		d := &blocks[i]
		if _, ok := d.Term().Kind.(*mir.CoroutineDrop); ok {
			d.Term().Kind = &mir.Return{}
			d.Statements = append(d.Statements, returnPollReadyAssign(tcx, si))
		}
	}

	// The return place becomes Poll<()>.
	poll := tcx.AdtDef(tcx.RequireLangItem(middle.LangItemPoll, body.Span))
	body.LocalDecls[mir.ReturnPlace] = mir.LocalDecl{Mutability: ty.Mut, Ty: ty.NewAdt(poll, ty.NewArgsFromTys(ty.Types.Unit)), SourceInfo: si}

	if v.isGen() {
		makeCoroutineStateArgumentIndirect(body)
	} else {
		makeCoroutineStateArgumentPinned(tcx, body)
	}

	mirxform.RemoveDeadBlocks(body)
	mirxform.AbortUnwindingCalls(tcx, body)
	mirxform.DerefFinder(tcx, body, false)

	if v.kind.IsAsyncDesugaring() {
		transformAsyncContext(tcx, body)
	}
	return body
}

// fixReturnPendingVisitor turns the `_0 = Poll::<T>::Pending` (and
// AsyncGenPending) assignments of an async drop body into
// `_0 = Poll::<()>::Pending` (rustc FixReturnPendingVisitor).
type fixReturnPendingVisitor struct {
	mir.MutVisitorBase
	tcx *middle.Ctxt
}

func (f *fixReturnPendingVisitor) VisitAssign(p *mir.Place, rv *mir.Rvalue, _ mir.Location) {
	if p.Local != mir.ReturnPlace {
		return
	}
	switch r := (*rv).(type) {
	case *mir.Aggregate:
		if r.Kind.Kind == mir.AggAdt {
			k := *r.Kind
			k.Args = ty.NewArgsFromTys(ty.Types.Unit)
			r.Kind = &k
		}
	case *mir.Use:
		c := r.Operand.Constant()
		if c == nil || c.Const.Kind != mir.ConstUnevaluated {
			return
		}
		pending, ok := f.tcx.LangItem(middle.LangItemAsyncGenPending)
		if !ok || c.Const.Uneval.Def != pending {
			return
		}
		poll, _ := f.tcx.LangItem(middle.LangItemPoll)
		*rv = makeAggregateAdt(poll, 1, ty.NewArgsFromTys(ty.Types.Unit), nil)
	}
}

// createCoroutineDropShimProxyAsync builds the body of the
// future_drop_poll proxy of a coroutine with a synchronous drop: it drops
// the coroutine and returns Poll::Ready(()) (rustc
// create_coroutine_drop_shim_proxy_async).
func createCoroutineDropShimProxyAsync(tcx *middle.Ctxt, src *mir.Body, kind ty.CoroutineKind) *mir.Body {
	body := src.Clone()
	body.Coroutine = nil
	body.BasicBlocks.SetBlocks(nil)
	body.VarDebugInfo = nil
	// Keep the return place and the arguments.
	body.LocalDecls = body.LocalDecls[:1+body.ArgCount]

	si := mir.OutermostSourceInfo(body.Span)
	poll := tcx.AdtDef(tcx.RequireLangItem(middle.LangItemPoll, body.Span))
	body.LocalDecls[mir.ReturnPlace] = mir.LocalDecl{Mutability: ty.Mut, Ty: ty.NewAdt(poll, ty.NewArgsFromTys(ty.Types.Unit)), SourceInfo: si}

	callBB := body.BasicBlocks.Push(mir.BasicBlockData{})
	retBB := insertPollReadyBlock(tcx, body)
	body.BasicBlocks.Mut()[callBB].Terminator = &mir.Terminator{SourceInfo: si, Kind: &mir.Drop{
		Place:  mir.PlaceFromLocal(selfArg),
		Target: retBB,
		Unwind: mir.UnwindActionContinue,
		Drop:   mir.NoBlock,
	}}

	makeCoroutineStateArgumentPinned(tcx, body)
	mirxform.DerefFinder(tcx, body, false)
	if kind.IsAsyncDesugaring() {
		transformAsyncContext(tcx, body)
	}
	return body
}
