package coroutine

import (
	"os"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/dataflow"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirxform"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// validateMIR enables the EnsureCoroutineFieldAssignmentsNeverAlias check
// (rustc -Zvalidate-mir), like mirxform's MIR validation. It is read once
// at startup.
var validateMIR = os.Getenv("GORUSTC_VALIDATE_MIR") != ""

// suspensionPoint is a Yield of the coroutine (rustc SuspensionPoint).
type suspensionPoint struct {
	// state is the discriminant used while suspended here.
	state int
	// resume is the block execution continues at after resumption.
	resume mir.BasicBlock
	// resumeArg is where the resume argument is moved on resumption.
	resumeArg mir.Place
	// drop is the block run when the coroutine is dropped here, or
	// NoBlock.
	drop mir.BasicBlock
	// storageLiveness are the locals with live storage here.
	storageLiveness *localSet
}

// transformVisitor rewrites the locals saved across suspension points into
// fields of the coroutine state and every return and yield into a state
// change plus a return of the coroutine's result (rustc TransformVisitor).
type transformVisitor struct {
	mir.MutVisitorBase
	tcx  *middle.Ctxt
	kind ty.CoroutineKind
	// discrTy is the type of the coroutine state discriminant.
	discrTy *ty.Ty
	remap   []remapEntry
	// storageLiveness holds, for each suspending block, the locals with
	// live storage across its Yield.
	storageLiveness  []*localSet
	suspensionPoints []suspensionPoint
	// alwaysLiveLocals are the locals without storage markers.
	alwaysLiveLocals *localSet
	// newRetLocal holds the CoroutineState/Poll/Option result.
	newRetLocal mir.Local
	oldYieldTy  *ty.Ty
	oldRetTy    *ty.Ty
	patch       *mir.MirPatch
}

func (v *transformVisitor) remapOf(l mir.Local) remapEntry {
	if int(l) < len(v.remap) {
		return v.remap[l]
	}
	return remapEntry{}
}

func (v *transformVisitor) isAsync() bool {
	return v.kind.Tag == ty.DesugaredCoroutine && v.kind.Desugaring == ty.DesugarAsync
}

func (v *transformVisitor) isGen() bool {
	return v.kind.Tag == ty.DesugaredCoroutine && v.kind.Desugaring == ty.DesugarGen
}

func (v *transformVisitor) isAsyncGen() bool {
	return v.kind.Tag == ty.DesugaredCoroutine && v.kind.Desugaring == ty.DesugarAsyncGen
}

// asyncGenYieldTy returns T of the `Poll<Option<T>>` yield type of an
// async gen coroutine.
func (v *transformVisitor) asyncGenYieldTy() *ty.Ty {
	return v.oldYieldTy.Args().TypeAt(0).Args().TypeAt(0)
}

// asyncGenFinished returns the operand `AsyncGenFinished::<T>` (the
// `Poll::Ready(None)` constant) of type oldYieldTy.
func (v *transformVisitor) asyncGenFinished(span base.Span) mir.Rvalue {
	def := v.tcx.RequireLangItem(middle.LangItemAsyncGenFinished, span)
	c := mir.UnevaluatedOf(mir.UnevaluatedConst{Def: def, Args: ty.NewArgsFromTys(v.asyncGenYieldTy())}, v.oldYieldTy)
	return &mir.Use{Operand: mir.ConstantOf(&mir.ConstOperand{Span: span, Const: c})}
}

// insertNoneRetBlock adds the block returning the value of a resumed
// finished gen (None) or async gen (Poll::Ready(None)) coroutine (rustc
// insert_none_ret_block).
func (v *transformVisitor) insertNoneRetBlock(body *mir.Body) mir.BasicBlock {
	si := mir.OutermostSourceInfo(body.Span)
	var none mir.Rvalue
	switch {
	case v.isGen():
		opt := v.tcx.RequireLangItem(middle.LangItemOption, body.Span)
		none = makeAggregateAdt(opt, 0, ty.NewArgsFromTys(v.oldYieldTy), nil)
	case v.isAsyncGen():
		none = v.asyncGenFinished(si.Span)
	default:
		base.Bugf("coroutine: %v coroutines are not fused", v.kind)
	}
	return body.BasicBlocks.Push(mir.BasicBlockData{
		Statements: []mir.Statement{mir.NewAssign(si, mir.ReturnPlaceP, none)},
		Terminator: &mir.Terminator{SourceInfo: si, Kind: &mir.Return{}},
	})
}

// makeState appends the assignment of the coroutine's result for a
// return (isReturn) or yield of val to newRetLocal (rustc make_state).
func (v *transformVisitor) makeState(val mir.Operand, si mir.SourceInfo, isReturn bool, stmts *[]mir.Statement) {
	var rv mir.Rvalue
	switch {
	case v.isAsync():
		poll := v.tcx.RequireLangItem(middle.LangItemPoll, si.Span)
		args := ty.NewArgsFromTys(v.oldRetTy)
		if isReturn {
			rv = makeAggregateAdt(poll, 0, args, []mir.Operand{val}) // Poll::Ready(val)
		} else {
			rv = makeAggregateAdt(poll, 1, args, nil) // Poll::Pending
		}
	case v.isGen():
		opt := v.tcx.RequireLangItem(middle.LangItemOption, si.Span)
		args := ty.NewArgsFromTys(v.oldYieldTy)
		if isReturn {
			rv = makeAggregateAdt(opt, 0, args, nil) // None
		} else {
			rv = makeAggregateAdt(opt, 1, args, []mir.Operand{val}) // Some(val)
		}
	case v.isAsyncGen():
		if isReturn {
			rv = v.asyncGenFinished(si.Span)
		} else {
			rv = &mir.Use{Operand: val}
		}
	default:
		state := v.tcx.RequireLangItem(middle.LangItemCoroutineState, si.Span)
		args := ty.NewArgsFromTys(v.oldYieldTy, v.oldRetTy)
		variant := mir.VariantIdx(0) // CoroutineState::Yielded(val)
		if isReturn {
			variant = 1 // CoroutineState::Complete(val)
		}
		rv = makeAggregateAdt(state, variant, args, []mir.Operand{val})
	}
	*stmts = append(*stmts, mir.NewAssign(si, mir.PlaceFromLocal(v.newRetLocal), rv))
}

// makeField returns the place of field idx (of type t) of variant of the
// coroutine state.
func makeField(variant mir.VariantIdx, idx mir.FieldIdx, t *ty.Ty) mir.Place {
	return mir.NewPlace(selfArg, mir.DowncastElem("", variant), mir.FieldElem(idx, t))
}

// setDiscr returns the statement setting the coroutine state to state.
func setDiscr(state mir.VariantIdx, si mir.SourceInfo) mir.Statement {
	return mir.NewSetDiscriminant(si, mir.PlaceFromLocal(selfArg), state)
}

// getDiscr adds a temporary and returns the statement reading the
// coroutine state into it (rustc get_discr).
func (v *transformVisitor) getDiscr(body *mir.Body) (mir.Statement, mir.Place) {
	body.LocalDecls = append(body.LocalDecls, mir.NewLocalDecl(v.discrTy, body.Span))
	temp := mir.PlaceFromLocal(mir.Local(len(body.LocalDecls) - 1))
	assign := mir.NewAssign(mir.OutermostSourceInfo(body.Span), temp, &mir.Discriminant{Place: mir.PlaceFromLocal(selfArg)})
	return assign, temp
}

// replaceLocal swaps every reference to oldLocal and newLocal (rustc
// replace_local).
func (v *transformVisitor) replaceLocal(oldLocal, newLocal mir.Local, body *mir.Body) {
	body.LocalDecls[oldLocal], body.LocalDecls[newLocal] = body.LocalDecls[newLocal], body.LocalDecls[oldLocal]
	r := &renameLocalVisitor{from: oldLocal, to: newLocal}
	mir.WalkBodyMut(r, body)
	for i := range v.suspensionPoints {
		mir.WalkPlaceMut(r, &v.suspensionPoints[i].resumeArg, mir.CtxYield, mir.StartLocation)
	}
}

func (v *transformVisitor) VisitLocal(l *mir.Local, _ mir.PlaceContext, _ mir.Location) {
	if v.remapOf(*l).ok {
		base.Bugf("coroutine: saved local %v visited outside a place", *l)
	}
}

func (v *transformVisitor) VisitPlace(p *mir.Place, _ mir.PlaceContext, loc mir.Location) {
	if e := v.remapOf(p.Local); e.ok {
		replaceBase(p, makeField(e.variant, e.field, e.ty))
	}
	for _, elem := range p.Projection.Slice() {
		if elem.Kind != mir.ProjIndex {
			continue
		}
		// An Index projection takes a local, not a place: restore a saved
		// index local from the coroutine state before this location.
		if e := v.remapOf(elem.Local); e.ok {
			field := makeField(e.variant, e.field, e.ty)
			v.patch.AddAssign(loc, mir.PlaceFromLocal(elem.Local), &mir.Use{Operand: mir.CopyOf(field), NoRetag: true})
		}
	}
}

func (v *transformVisitor) VisitStatement(s *mir.Statement, loc mir.Location) {
	// Saved locals live in the coroutine state: drop their storage
	// markers.
	if (s.Kind == mir.StmtStorageLive || s.Kind == mir.StmtStorageDead) && v.remapOf(s.Local).ok {
		s.MakeNop()
	}
	mir.SuperStatementMut(v, s, loc)
}

func (v *transformVisitor) VisitTerminator(t *mir.Terminator, loc mir.Location) {
	// The Return terminators introduced by VisitBasicBlockData read the
	// already remapped return place.
	if _, ok := t.Kind.(*mir.Return); ok {
		return
	}
	mir.SuperTerminatorMut(v, t, loc)
}

func (v *transformVisitor) VisitBasicBlockData(bb mir.BasicBlock, d *mir.BasicBlockData) {
	switch k := d.Term().Kind.(type) {
	case *mir.Return:
		si := d.Term().SourceInfo
		// Assign the value first: the return place may be declared dead
		// below.
		v.makeState(mir.MoveOf(mir.ReturnPlaceP), si, true, &d.Statements)
		d.Statements = append(d.Statements, setDiscr(mir.CoroutineReturned, si))
		d.Term().Kind = &mir.Return{}
	case *mir.Yield:
		si := d.Term().SourceInfo
		v.makeState(mir.CloneOperand(k.Value), si, false, &d.Statements)
		state := mir.CoroutineReservedVariants + len(v.suspensionPoints)

		// The resume argument's base local may itself be saved.
		resumeArg := k.ResumeArg
		if e := v.remapOf(resumeArg.Local); e.ok {
			replaceBase(&resumeArg, makeField(e.variant, e.field, e.ty))
		}

		storageLiveness := v.storageLiveness[bb].Clone()
		for i := range v.alwaysLiveLocals.DomainSize() {
			l := mir.Local(i)
			if storageLiveness.Contains(l) && !v.remapOf(l).ok && !v.alwaysLiveLocals.Contains(l) {
				d.Statements = append(d.Statements, mir.NewStorageDead(si, l))
			}
		}

		v.suspensionPoints = append(v.suspensionPoints, suspensionPoint{
			state:           state,
			resume:          k.Resume,
			resumeArg:       resumeArg,
			drop:            k.Drop,
			storageLiveness: storageLiveness,
		})
		d.Statements = append(d.Statements, setDiscr(mir.VariantIdx(state), si))
		d.Term().Kind = &mir.Return{}
	}
	mir.SuperBasicBlockDataMut(v, bb, d)
}

// replaceBase rewrites place to be relative to newBase.
func replaceBase(place *mir.Place, newBase mir.Place) {
	elems := append(append([]mir.PlaceElem(nil), newBase.Projection.Slice()...), place.Projection.Slice()...)
	*place = mir.NewPlace(newBase.Local, elems...)
}

// renameLocalVisitor swaps from and to everywhere except in the implicit
// return place read of Return (rustc RenameLocalVisitor).
type renameLocalVisitor struct {
	mir.MutVisitorBase
	from, to mir.Local
}

func (r *renameLocalVisitor) VisitLocal(l *mir.Local, _ mir.PlaceContext, _ mir.Location) {
	switch *l {
	case r.from:
		*l = r.to
	case r.to:
		*l = r.from
	}
}

func (r *renameLocalVisitor) VisitTerminator(t *mir.Terminator, loc mir.Location) {
	if _, ok := t.Kind.(*mir.Return); ok {
		return
	}
	mir.SuperTerminatorMut(r, t, loc)
}

// selfArgVisitor rebases every place on the coroutine argument onto
// newBase (rustc SelfArgVisitor).
type selfArgVisitor struct {
	mir.MutVisitorBase
	newBase mir.Place
}

func (s *selfArgVisitor) VisitLocal(l *mir.Local, _ mir.PlaceContext, _ mir.Location) {
	if *l == selfArg {
		base.Bugf("coroutine: coroutine argument used outside a place")
	}
}

func (s *selfArgVisitor) VisitPlace(p *mir.Place, _ mir.PlaceContext, _ mir.Location) {
	if p.Local == selfArg {
		replaceBase(p, s.newBase)
	}
	for _, e := range p.Projection.Slice() {
		if e.Kind == mir.ProjIndex && e.Local == selfArg {
			base.Bugf("coroutine: coroutine argument used as an index")
		}
	}
}

func makeAggregateAdt(def base.DefId, variant mir.VariantIdx, args ty.GenericArgs, ops []mir.Operand) mir.Rvalue {
	return &mir.Aggregate{
		Kind:     &mir.AggregateKind{Kind: mir.AggAdt, Def: def, Variant: variant, Args: args, ActiveField: mir.NoField},
		Operands: ops,
	}
}

// makeCoroutineStateArgumentIndirect turns the by-value coroutine argument
// into `&mut Coroutine` (rustc make_coroutine_state_argument_indirect).
func makeCoroutineStateArgumentIndirect(body *mir.Body) {
	body.LocalDecls[selfArg].Ty = ty.NewMutRef(body.LocalDecls[selfArg].Ty)
	mir.WalkBodyMut(&selfArgVisitor{newBase: mir.PlaceFromLocal(selfArg).Deref()}, body)
}

// makeCoroutineStateArgumentPinned turns the by-value coroutine argument
// into `Pin<&mut Coroutine>`, read into a `&mut Coroutine` local at entry
// (rustc make_coroutine_state_argument_pinned).
func makeCoroutineStateArgumentPinned(tcx *middle.Ctxt, body *mir.Body) {
	refTy := ty.NewMutRef(body.LocalDecls[selfArg].Ty)
	pin := tcx.AdtDef(tcx.RequireLangItem(middle.LangItemPin, body.Span))
	body.LocalDecls[selfArg].Ty = ty.NewAdt(pin, ty.NewArgsFromTys(refTy))

	body.LocalDecls = append(body.LocalDecls, mir.NewLocalDecl(refTy, body.Span))
	unpinned := mir.Local(len(body.LocalDecls) - 1)
	mir.WalkBodyMut(&selfArgVisitor{newBase: mir.PlaceFromLocal(unpinned).Deref()}, body)

	si := mir.OutermostSourceInfo(body.Span)
	pinField := mir.NewPlace(selfArg, mir.FieldElem(0, refTy))
	insertStatements(body, mir.StartBlock, 0, mir.NewAssign(si, mir.PlaceFromLocal(unpinned), &mir.Use{Operand: mir.CopyOf(pinField)}))
}

// insertStatements inserts stmts into block bb before statement index at.
func insertStatements(body *mir.Body, bb mir.BasicBlock, at int, stmts ...mir.Statement) {
	d := &body.BasicBlocks.Mut()[bb]
	n := make([]mir.Statement, 0, len(d.Statements)+len(stmts))
	n = append(append(append(n, d.Statements[:at]...), stmts...), d.Statements[at:]...)
	d.Statements = n
}

// taskContextTy returns `&mut Context<'_>` (rustc Ty::new_task_context).
func taskContextTy(tcx *middle.Ctxt, span base.Span) *ty.Ty {
	ctx := tcx.AdtDef(tcx.RequireLangItem(middle.LangItemContext, span))
	return ty.NewMutRef(ty.NewAdt(ctx, ty.GenericArgs{}))
}

// resumeNonNullTy returns the type of ResumeTy's field,
// `NonNull<Context<'static>>`.
func resumeNonNullTy(tcx *middle.Ctxt, body *mir.Body) (base.DefId, *ty.Ty) {
	def := tcx.RequireLangItem(middle.LangItemResumeTy, body.Span)
	field := tcx.AdtDef(def).NonEnumVariant().Fields[0].Did
	return def, middle.InstantiateAndNormalizeErasingRegions(tcx, ty.GenericArgs{}, bodyTypingEnv(tcx, body), tcx.TypeOf(field))
}

// transformAsyncContext makes the resume argument of an async body a
// `&mut Context<'_>`: the body keeps using a ResumeTy local, built from
// the argument at entry (rustc transform_async_context).
func transformAsyncContext(tcx *middle.Ctxt, body *mir.Body) {
	ctxRef := taskContextTy(tcx, body.Span)
	resumeTyDef, nonNullTy := resumeNonNullTy(tcx, body)

	body.LocalDecls = append(body.LocalDecls, mir.NewLocalDecl(ctxRef, body.Span))
	resumeLocal := mir.Local(len(body.LocalDecls) - 1)
	body.LocalDecls[ctxArg], body.LocalDecls[resumeLocal] = body.LocalDecls[resumeLocal], body.LocalDecls[ctxArg]
	mir.WalkBodyMut(&renameLocalVisitor{from: ctxArg, to: resumeLocal}, body)

	si := mir.OutermostSourceInfo(body.Span)
	body.LocalDecls = append(body.LocalDecls, mir.NewLocalDecl(nonNullTy, body.Span))
	nonNullLocal := mir.Local(len(body.LocalDecls) - 1)
	nonNull := mir.NewAssign(si, mir.PlaceFromLocal(nonNullLocal),
		&mir.Cast{Kind: mir.SimpleCast(mir.CastTransmute), Operand: mir.MoveOf(mir.PlaceFromLocal(ctxArg)), Ty: nonNullTy})
	resume := mir.NewAssign(si, mir.PlaceFromLocal(resumeLocal),
		makeAggregateAdt(resumeTyDef, 0, ty.GenericArgs{}, []mir.Operand{mir.MoveOf(mir.PlaceFromLocal(nonNullLocal))}))
	insertStatements(body, mir.StartBlock, 0, nonNull, resume)
}

// eliminateGetContextCalls replaces the `get_context(resume_ty)` calls of
// an async body by transmutes of the ResumeTy's pointer, so that liveness
// does not consider operand and result live at once (rustc
// eliminate_get_context_calls).
func eliminateGetContextCalls(tcx *middle.Ctxt, body *mir.Body) {
	ctxRef := taskContextTy(tcx, body.Span)
	_, nonNullTy := resumeNonNullTy(tcx, body)
	getContext := tcx.RequireLangItem(middle.LangItemGetContext, body.Span)
	blocks := body.BasicBlocks.Mut()
	for i := range blocks {
		d := &blocks[i]
		if d.IsCleanup {
			continue
		}
		t := d.Term()
		call, ok := t.Kind.(*mir.Call)
		if !ok || len(call.Args) != 1 {
			continue
		}
		if def, _, ok := callee(tcx, body, &call.Func); !ok || def != getContext {
			continue
		}
		place, ok := call.Args[0].Node.GetPlace()
		if !ok {
			continue
		}
		arg := &mir.Cast{Kind: mir.SimpleCast(mir.CastTransmute), Operand: mir.CopyOf(place.ProjectDeeper(mir.FieldElem(0, nonNullTy))), Ty: ctxRef}
		d.Statements = append(d.Statements, mir.NewAssign(t.SourceInfo, call.Destination, arg))
		t.Kind = &mir.Goto{Target: call.Target}
	}
}

// callee returns the fn item called by func, if it is one.
func callee(tcx *middle.Ctxt, body *mir.Body, fn *mir.Operand) (base.DefId, ty.GenericArgs, bool) {
	var t *ty.Ty
	if c := fn.Constant(); c != nil {
		t = c.Ty()
	} else if p, ok := fn.GetPlace(); ok {
		t = placeTy(tcx, body, p)
	}
	if t != nil && t.Kind() == ty.FnDef {
		return t.DefId(), t.Args(), true
	}
	return base.NoDef, ty.GenericArgs{}, false
}

// insertSwitch replaces the entry of body by a switch on the coroutine
// state dispatching to cases (state, block), or defaultBlock. The former
// entry block moves to the end (rustc insert_switch).
func insertSwitch(body *mir.Body, cases []switchCase, v *transformVisitor, defaultBlock mir.BasicBlock) {
	assign, discr := v.getDiscr(body)
	blocks := body.BasicBlocks.Mut()
	former := blocks[mir.StartBlock]
	blocks[mir.StartBlock] = mir.BasicBlockData{Statements: []mir.Statement{assign}}
	formerEntry := body.BasicBlocks.Push(former)

	values := make([]base.Uint128, len(cases))
	targets := make([]mir.BasicBlock, len(cases))
	for i, c := range cases {
		values[i] = base.U128From64(uint64(c.state))
		targets[i] = c.block
	}
	st := mir.NewSwitchTargets(values, targets, defaultBlock)
	for i, t := range st.Targets {
		if t == mir.StartBlock {
			st.Targets[i] = formerEntry
		}
	}
	body.BasicBlocks.Mut()[mir.StartBlock].Terminator = &mir.Terminator{
		SourceInfo: mir.OutermostSourceInfo(body.Span),
		Kind:       &mir.SwitchInt{Discr: mir.MoveOf(discr), Targets: st},
	}
}

// switchCase is an entry of the state switch: state dispatches to block.
type switchCase struct {
	state int
	block mir.BasicBlock
}

func insertTermBlock(body *mir.Body, k mir.TerminatorKind) mir.BasicBlock {
	return body.BasicBlocks.Push(mir.BasicBlockData{Terminator: &mir.Terminator{SourceInfo: mir.OutermostSourceInfo(body.Span), Kind: k}})
}

// returnPollReadyAssign returns `_0 = Poll::<()>::Ready(const ())`.
func returnPollReadyAssign(tcx *middle.Ctxt, si mir.SourceInfo) mir.Statement {
	poll := tcx.RequireLangItem(middle.LangItemPoll, si.Span)
	ready := makeAggregateAdt(poll, 0, ty.NewArgsFromTys(ty.Types.Unit), []mir.Operand{mir.ZeroSizedConstant(ty.Types.Unit, si.Span)})
	return mir.NewAssign(si, mir.ReturnPlaceP, ready)
}

func insertPollReadyBlock(tcx *middle.Ctxt, body *mir.Body) mir.BasicBlock {
	si := mir.OutermostSourceInfo(body.Span)
	return body.BasicBlocks.Push(mir.BasicBlockData{
		Statements: []mir.Statement{returnPollReadyAssign(tcx, si)},
		Terminator: &mir.Terminator{SourceInfo: si, Kind: &mir.Return{}},
	})
}

// insertPanicBlock adds a block that panics with msg (an
// `assert(const false)` looping to itself).
func insertPanicBlock(body *mir.Body, msg *mir.AssertKind) mir.BasicBlock {
	self := mir.BasicBlock(body.BasicBlocks.Len())
	return insertTermBlock(body, &mir.Assert{
		Cond:     mir.ConstantOf(&mir.ConstOperand{Span: body.Span, Const: mir.BoolConst(false)}),
		Expected: true,
		Msg:      msg,
		Target:   self,
		Unwind:   mir.UnwindActionContinue,
	})
}

// canReturn reports whether the coroutine body may return (rustc
// can_return).
func canReturn(tcx *middle.Ctxt, body *mir.Body, env ty.TypingEnv) bool {
	// Returning with an uninhabited return type is undefined behavior.
	if tcx.IsPrivatelyUninhabited(body.ReturnTy(), env, body.Source.DefId().Krate) {
		return false
	}
	for _, bd := range body.BasicBlocks.All() {
		if _, ok := bd.Term().Kind.(*mir.Return); ok {
			return true
		}
	}
	return false
}

// canUnwind reports whether the body may unwind (rustc can_unwind).
func canUnwind(tcx *middle.Ctxt, body *mir.Body) bool {
	if tcx.Sess().Opts.Panic != session.PanicUnwind {
		return false
	}
	for _, bd := range body.BasicBlocks.All() {
		if mir.Unwind(bd.Term()) != nil {
			return true
		}
	}
	return false
}

// generatePoisonBlockAndRedirectUnwindsThere makes every unwind out of the
// body go through a cleanup block that poisons the coroutine (rustc
// generate_poison_block_and_redirect_unwinds_there).
func generatePoisonBlockAndRedirectUnwindsThere(body *mir.Body) {
	si := mir.OutermostSourceInfo(body.Span)
	poison := body.BasicBlocks.Push(mir.BasicBlockData{
		Statements: []mir.Statement{setDiscr(mir.CoroutinePoisoned, si)},
		Terminator: &mir.Terminator{SourceInfo: si, Kind: &mir.UnwindResume{}},
		IsCleanup:  true,
	})
	blocks := body.BasicBlocks.Mut()
	for i := range blocks {
		d := &blocks[i]
		t := d.Term()
		if _, ok := t.Kind.(*mir.UnwindResume); ok {
			if mir.BasicBlock(i) != poison {
				t.Kind = &mir.Goto{Target: poison}
			}
		} else if !d.IsCleanup {
			if u := mir.Unwind(t); u != nil && u.Kind == mir.UnwindContinue {
				*u = mir.UnwindActionCleanup(poison)
			}
		}
	}
}

// createCoroutineResumeFunction turns the transformed body into the
// Coroutine::resume / Future::poll / Iterator::next /
// AsyncIterator::poll_next implementation (rustc
// create_coroutine_resume_function).
func createCoroutineResumeFunction(tcx *middle.Ctxt, v *transformVisitor, body *mir.Body, canRet, canUnw bool) {
	if canUnw {
		generatePoisonBlockAndRedirectUnwindsThere(body)
	}
	cases := createCases(body, v, opResume)

	// Unresumed starts at the original entry.
	cases = insertCase(cases, 0, switchCase{int(mir.CoroutineUnresumed), mir.StartBlock})

	// Resuming a poisoned coroutine panics.
	if canUnw {
		cases = insertCase(cases, 1, switchCase{int(mir.CoroutinePoisoned),
			insertPanicBlock(body, &mir.AssertKind{Kind: mir.AssertResumedAfterPanic, Coroutine: v.kind})})
	}

	if canRet {
		var block mir.BasicBlock
		switch {
		case v.isGen(), v.isAsyncGen():
			block = v.insertNoneRetBlock(body)
		case tcx.IsAsyncDropInPlaceCoroutine(body.Source.DefId()):
			// The async drop of such a coroutine keeps polling the
			// original coroutine.
			block = insertPollReadyBlock(tcx, body)
		default:
			block = insertPanicBlock(body, &mir.AssertKind{Kind: mir.AssertResumedAfterReturn, Coroutine: v.kind})
		}
		cases = insertCase(cases, 1, switchCase{int(mir.CoroutineReturned), block})
	}

	defaultBlock := insertTermBlock(body, &mir.Unreachable{})
	insertSwitch(body, cases, v, defaultBlock)

	if v.isGen() {
		// Iterator::next takes `&mut self`, not a pinned argument.
		makeCoroutineStateArgumentIndirect(body)
		// It has no resume argument: initialize the unit resume local at
		// every entry.
		si := mir.OutermostSourceInfo(body.Span)
		insertStatements(body, mir.StartBlock, 0, mir.NewAssign(si, mir.PlaceFromLocal(ctxArg), &mir.Use{Operand: mir.ZeroSizedConstant(ty.Types.Unit, si.Span)}))
	} else {
		makeCoroutineStateArgumentPinned(tcx, body)
	}

	// Remove the drop part of the function, now unreachable.
	mirxform.RemoveDeadBlocks(body)
	mirxform.AbortUnwindingCalls(tcx, body)
	// Fix derefs that are not the first projection.
	mirxform.DerefFinder(tcx, body, false)

	if v.kind.IsAsyncDesugaring() {
		transformAsyncContext(tcx, body)
	}
}

func insertCase(cases []switchCase, i int, c switchCase) []switchCase {
	cases = append(cases, switchCase{})
	copy(cases[i+1:], cases[i:])
	cases[i] = c
	return cases
}

// operation is what a coroutine entry does (rustc Operation).
type operation uint8

const (
	opResume operation = iota
	opDrop
	opAsyncDrop
)

func (o operation) targetBlock(p *suspensionPoint) mir.BasicBlock {
	if o == opResume {
		return p.resume
	}
	return p.drop
}

// createCases adds, for every suspension point with a target for op, a
// block restoring the storage of the locals live there and moving the
// resume argument into place, and returns the (state, block) cases (rustc
// create_cases).
func createCases(body *mir.Body, v *transformVisitor, op operation) []switchCase {
	si := mir.OutermostSourceInfo(body.Span)
	var cases []switchCase
	for i := range v.suspensionPoints {
		p := &v.suspensionPoints[i]
		target := op.targetBlock(p)
		if target == mir.NoBlock {
			continue
		}
		var stmts []mir.Statement
		for l := range len(body.LocalDecls) {
			local := mir.Local(l)
			if p.storageLiveness.ContainsLoose(local) && !v.remapOf(local).ok && !v.alwaysLiveLocals.Contains(local) {
				stmts = append(stmts, mir.NewStorageLive(si, local))
			}
		}
		if op != opDrop {
			if _, ok := p.resumeArg.AsLocal(); !ok || p.resumeArg.Local != ctxArg {
				stmts = append(stmts, mir.NewAssign(si, p.resumeArg, &mir.Use{Operand: mir.MoveOf(mir.PlaceFromLocal(ctxArg))}))
			}
		}
		block := body.BasicBlocks.Push(mir.BasicBlockData{
			Statements: stmts,
			Terminator: &mir.Terminator{SourceInfo: si, Kind: &mir.Goto{Target: target}},
		})
		cases = append(cases, switchCase{p.state, block})
	}
	return cases
}

// bodyTypingEnv is rustc Body::typing_env: the non-body-analysis env before
// the runtime phases, the post-analysis env after.
func bodyTypingEnv(tcx *middle.Ctxt, body *mir.Body) ty.TypingEnv {
	def := body.Source.DefId()
	if body.Phase.IsRuntime() {
		return tcx.TypingEnvPostAnalysis(def)
	}
	return tcx.TypingEnvNonBodyAnalysis(def)
}

// StateTransform is rustc's StateTransform pass on a coroutine body: it
// computes the coroutine layout, rewrites body into the resume function
// and stores the layout and the drop shims in body.Coroutine. Bodies
// without coroutine info are left alone.
func StateTransform(tcx *middle.Ctxt, body *mir.Body) {
	oldYieldTy := body.YieldTy()
	if oldYieldTy == nil {
		return
	}
	oldRetTy := body.ReturnTy()
	if c := body.Coroutine; c.CoroutineDrop != nil || c.CoroutineDropAsync != nil {
		base.Bugf("coroutine: StateTransform ran twice on %v", body.Source.DefId())
	}

	coroutineTy := body.LocalDecls[selfArg].Ty
	kind := body.CoroutineKind()
	if coroutineTy.Kind() != ty.Coroutine {
		base.Bugf("coroutine: unexpected coroutine type %v", coroutineTy)
	}
	discrTy := ty.Types.U32

	var newRetTy *ty.Ty
	switch {
	case kind.Tag == ty.DesugaredCoroutine && kind.Desugaring == ty.DesugarAsync:
		poll := tcx.AdtDef(tcx.RequireLangItem(middle.LangItemPoll, body.Span))
		newRetTy = ty.NewAdt(poll, ty.NewArgsFromTys(oldRetTy))
	case kind.Tag == ty.DesugaredCoroutine && kind.Desugaring == ty.DesugarGen:
		opt := tcx.AdtDef(tcx.RequireLangItem(middle.LangItemOption, body.Span))
		newRetTy = ty.NewAdt(opt, ty.NewArgsFromTys(oldYieldTy))
	case kind.Tag == ty.DesugaredCoroutine && kind.Desugaring == ty.DesugarAsyncGen:
		// The yield type already is `Poll<Option<T>>`.
		newRetTy = oldYieldTy
	default:
		state := tcx.AdtDef(tcx.RequireLangItem(middle.LangItemCoroutineState, body.Span))
		newRetTy = ty.NewAdt(state, ty.NewArgsFromTys(oldYieldTy, oldRetTy))
	}

	// Drop elaboration turned async drops into yield loops; the coroutine
	// needs an async drop if one is reachable from a Yield's drop target.
	hasAsync := hasAsyncDrops(body)

	if kind.IsAsyncDesugaring() {
		eliminateGetContextCalls(tcx, body)
	}

	alwaysLive := dataflow.AlwaysStorageLiveLocals(body)
	movable := kind.GetMovability() == ty.Movable
	info := localsLiveAcrossSuspendPoints(body, alwaysLive, movable)

	if validateMIR {
		ensureCoroutineFieldAssignmentsNeverAlias(body, &info.savedLocals, info.storageConflicts)
	}

	remap, layout, storageLiveness := computeLayout(info, body)

	canRet := canReturn(tcx, body, bodyTypingEnv(tcx, body))

	// RETURN_PLACE is renamed to newRetLocal below; RETURN_PLACE then
	// becomes a fresh local of the new return type.
	body.LocalDecls = append(body.LocalDecls, mir.NewLocalDecl(newRetTy, body.Span))
	newRetLocal := mir.Local(len(body.LocalDecls) - 1)

	v := &transformVisitor{
		tcx:              tcx,
		kind:             kind,
		discrTy:          discrTy,
		remap:            remap,
		storageLiveness:  storageLiveness,
		alwaysLiveLocals: alwaysLive,
		newRetLocal:      newRetLocal,
		oldRetTy:         oldRetTy,
		oldYieldTy:       oldYieldTy,
		patch:            mir.NewMirPatch(body),
	}
	mir.WalkBodyMut(v, body)

	// Swap the real RETURN_PLACE and the provisional newRetLocal.
	v.replaceLocal(mir.ReturnPlace, newRetLocal, body)

	// Arguments are not assigned explicitly on entry: save the ones that
	// live in the coroutine state.
	si := mir.OutermostSourceInfo(body.Span)
	var saveArgs []mir.Statement
	for _, a := range body.Args() {
		e := v.remapOf(a)
		if !e.ok {
			continue
		}
		saveArgs = append(saveArgs, mir.NewAssign(si, makeField(e.variant, e.field, e.ty), &mir.Use{Operand: mir.MoveOf(mir.PlaceFromLocal(a))}))
	}
	insertStatements(body, mir.StartBlock, 0, saveArgs...)
	v.patch.Apply(body)
	v.patch = nil

	// Gen bodies have no context argument.
	if v.isGen() {
		body.ArgCount = 1
	}

	// The original arguments are no longer arguments.
	for i := range body.VarDebugInfo {
		body.VarDebugInfo[i].ArgumentIndex = 0
	}

	body.Coroutine.YieldTy = nil
	body.Coroutine.ResumeTy = nil
	body.Coroutine.CoroutineLayout = layout

	// `drop(coroutine)` drops the upvars of an unresumed coroutine; it is
	// expanded to a drop ladder by elaborateCoroutineDrops.
	dropClean := insertCleanDrop(tcx, body, hasAsync)
	elaborateCoroutineDrops(tcx, body)

	canUnw := canUnwind(tcx, body)

	if hasAsync {
		body.Coroutine.CoroutineDropAsync = createCoroutineDropShimAsync(tcx, v, body, dropClean, canUnw)
	} else {
		body.Coroutine.CoroutineDrop = createCoroutineDropShim(tcx, v, coroutineTy, body, dropClean)
		body.Coroutine.CoroutineDropProxyAsync = createCoroutineDropShimProxyAsync(tcx, body, kind)
	}

	createCoroutineResumeFunction(tcx, v, body, canRet, canUnw)
}

// ensureCoroutineFieldAssignmentsNeverAlias checks that no assignment
// copies between two saved locals whose storage is not marked as
// conflicting: non-conflicting saved locals may share memory, and the two
// sides of an assignment must not alias (rustc
// EnsureCoroutineFieldAssignmentsNeverAlias, run before the transform).
func ensureCoroutineFieldAssignmentsNeverAlias(body *mir.Body, saved *savedLocals, conflicts *mir.BitMatrix) {
	direct := func(p mir.Place) (mir.CoroutineSavedLocal, bool) {
		if p.IsIndirect() {
			return 0, false
		}
		return saved.get(p.Local)
	}
	check := func(lhs mir.Place, loc mir.Location, rhs func(func(mir.Place))) {
		l, ok := direct(lhs)
		if !ok {
			return
		}
		rhs(func(p mir.Place) {
			if r, ok := direct(p); ok && !conflicts.Contains(int(l), int(r)) {
				base.Bugf("coroutine: assignment between saved locals whose storage does not conflict at %v: _s%d = _s%d", loc, l, r)
			}
		})
	}
	for i, bd := range body.BasicBlocks.All() {
		bb := mir.BasicBlock(i)
		for j := range bd.Statements {
			s := &bd.Statements[j]
			if s.Kind != mir.StmtAssign {
				continue
			}
			loc := mir.Location{Block: bb, StatementIndex: j}
			check(s.Place, loc, func(f func(mir.Place)) { walkPlacesInRvalue(body, s.Rvalue, loc, f) })
		}
		loc := mir.Location{Block: bb, StatementIndex: len(bd.Statements)}
		switch k := bd.Term().Kind.(type) {
		case *mir.Call:
			if k.Target == mir.NoBlock {
				continue
			}
			check(k.Destination, loc, func(f func(mir.Place)) {
				walkPlacesInOperand(&k.Func, f)
				for a := range k.Args {
					walkPlacesInOperand(&k.Args[a].Node, f)
				}
			})
		case *mir.Yield:
			check(k.ResumeArg, loc, func(f func(mir.Place)) { walkPlacesInOperand(&k.Value, f) })
		}
	}
}

// placeCollector calls f for every place visited.
type placeCollector struct {
	mir.VisitorBase
	f func(mir.Place)
}

func (c *placeCollector) VisitPlace(p *mir.Place, _ mir.PlaceContext, _ mir.Location) { c.f(*p) }

func walkPlacesInRvalue(_ *mir.Body, rv mir.Rvalue, loc mir.Location, f func(mir.Place)) {
	mir.WalkRvalue(&placeCollector{f: f}, rv, loc)
}

func walkPlacesInOperand(op *mir.Operand, f func(mir.Place)) {
	if p, ok := op.GetPlace(); ok {
		f(p)
	}
}
