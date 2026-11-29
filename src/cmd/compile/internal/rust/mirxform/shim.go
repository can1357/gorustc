package mirxform

// Port of rustc_mir_transform/src/shim.rs: the builders of compiler-generated
// MIR bodies (call shims, clone shims, drop glue, thread-local accessors,
// fn-pointer helpers, ADT constructors). The builders return the raw body;
// the make_shim pass list is applied by the caller.

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// makeShim builds the raw MIR of shim instance k (rustc make_shim up to,
// but excluding, its pass list). The returned body is in phase Built.
func makeShim(tcx *middle.Ctxt, k ty.InstanceKind) *mir.Body {
	switch k.Tag {
	case ty.InstVTableShim:
		return buildCallShim(tcx, k, adjDeref, derefMutPtr, true, nil, k.Def)
	case ty.InstFnPtrShim:
		trait := tcx.Parent(k.Def)
		kind, ok := tcx.FnTraitKind(trait)
		if !ok {
			kind, ok = tcx.AsyncFnTraitKind(trait)
		}
		if !ok {
			base.Bugf("fn pointer %v is not an fn", k.Ty)
		}
		switch kind {
		case ty.ClosureFnOnce:
			return buildCallShim(tcx, k, adjIdentity, 0, true, k.Ty, base.NoDef)
		case ty.ClosureFn:
			return buildCallShim(tcx, k, adjDeref, derefImmRef, true, k.Ty, base.NoDef)
		default:
			return buildCallShim(tcx, k, adjDeref, derefMutRef, true, k.Ty, base.NoDef)
		}
	case ty.InstReifyShim:
		return buildCallShim(tcx, k, 0, 0, false, nil, k.Def)
	case ty.InstClosureOnceShim:
		fnMut := tcx.RequireLangItem(middle.LangItemFnMut, base.Span{})
		callMut := base.NoDef
		for _, it := range tcx.AssociatedItems(fnMut).InDefinitionOrder() {
			if it.IsFn() {
				callMut = it.Def
				break
			}
		}
		if !callMut.IsValid() {
			base.Bugf("FnMut has no method")
		}
		return buildCallShim(tcx, k, adjRefMut, 0, true, nil, callMut)
	case ty.InstConstructCoroutineInClosureShim:
		base.Unsupportedf(tcx.DefSpan(k.Def), "coroutine-closure call shim (ConstructCoroutineInClosure)")
		return nil
	case ty.InstDropGlue:
		if k.Ty != nil && k.Ty.IsCoroutine() {
			base.Bugf("make_shim: coroutine drop glue %v goes through coroutineDropShim", k.Ty)
		}
		return buildDropShim(tcx, k.Def, k.Ty, tcx.TypingEnvPostAnalysis(k.Def))
	case ty.InstThreadLocalShim:
		return buildThreadLocalShim(tcx, k)
	case ty.InstCloneShim:
		return buildCloneShim(tcx, k.Def, k.Ty)
	case ty.InstFnPtrAsPtrShim:
		return buildFnPtrAsPtrShim(tcx, k.Def, k.Ty)
	case ty.InstFnPtrFromPtrShim:
		return buildFnPtrFromPtrShim(tcx, k.Def, k.Ty)
	case ty.InstFutureDropPollShim:
		base.Unsupportedf(tcx.DefSpan(k.Def), "async drop: future drop poll shim for %v", k.Ty)
	case ty.InstAsyncDropGlueCtorShim:
		base.Unsupportedf(tcx.DefSpan(k.Def), "async drop: async drop glue constructor for %v", k.Ty)
	case ty.InstAsyncDropGlue:
		base.Unsupportedf(tcx.DefSpan(k.Def), "async drop: async drop glue for %v", k.Ty)
	default:
		base.Bugf("make_shim: %v is not a shim", k)
	}
	return nil
}

// coroutineDropShim returns the drop glue of a coroutine type: the
// coroutine's drop shim (or, for a by-move FnOnce coroutine of a
// coroutine-closure, the by-move body's) instantiated with the type's args.
// rustc runs only MentionedItems, AbortUnwindingCalls and CriticalCallEdges
// on it. ok is false when k is not coroutine drop glue.
func coroutineDropShim(tcx *middle.Ctxt, k ty.InstanceKind) (*mir.Body, bool) {
	if k.Tag != ty.InstDropGlue || k.Ty == nil || !k.Ty.IsCoroutine() {
		return nil, false
	}
	def := k.Ty.DefId()
	args := k.Ty.Args()
	idTy := tcx.TypeOf(def)
	if idTy.Kind() != ty.Coroutine {
		base.Bugf("type_of coroutine %v is %v", def, idTy)
	}
	var drop *mir.Body
	if idTy.CoroutineArgs().KindTy() == k.Ty.CoroutineArgs().KindTy() {
		drop = tcx.OptimizedMir(def).CoroutineDrop()
	} else {
		if kind, ok := k.Ty.CoroutineArgs().KindTy().ToOptClosureKind(); !ok || kind != ty.ClosureFnOnce {
			base.Bugf("coroutine drop glue: unexpected kind of %v", k.Ty)
		}
		drop = tcx.OptimizedMir(tcx.CoroutineByMoveBodyDefId(def)).CoroutineDrop()
	}
	if drop == nil {
		base.Bugf("coroutine %v has no drop shim", def)
	}
	return mirutil.InstantiateMir(drop, args), true
}

// adjustment is rustc's Adjustment of the receiver of a call shim.
type adjustment uint8

const (
	// adjIdentity passes the receiver as-is.
	adjIdentity adjustment = iota
	// adjDeref receives a pointer to self and calls the target with *self.
	adjDeref
	// adjRefMut receives self and calls the target with &mut self, dropping
	// self afterwards.
	adjRefMut
)

// derefSource is the kind of pointer an adjDeref receiver comes through.
type derefSource uint8

const (
	derefImmRef derefSource = iota
	derefMutRef
	derefMutPtr
)

// localDeclsForSig returns the return local and the (immutable) argument
// locals of sig.
func localDeclsForSig(sig *ty.FnSig, span base.Span) []mir.LocalDecl {
	ins := sig.Inputs()
	decls := make([]mir.LocalDecl, 0, len(ins)+1)
	decls = append(decls, mir.NewLocalDecl(sig.Output(), span))
	for _, t := range ins {
		decls = append(decls, mir.NewLocalDecl(t, span).Immutable())
	}
	return decls
}

// newShimBody wraps blocks and locals into a body with one source scope
// and no required consts (rustc new_body).
func newShimBody(source mir.MirSource, blocks []mir.BasicBlockData, locals []mir.LocalDecl, argCount int, span base.Span) *mir.Body {
	scopes := []mir.SourceScopeData{{Span: span, ParentScope: mir.NoSourceScope, InlinedParentScope: mir.NoSourceScope}}
	b := mir.NewBody(source, blocks, scopes, locals, argCount, nil, span, nil)
	b.RequiredConsts = []mir.ConstOperand{}
	return b
}

func shimSource(k ty.InstanceKind) mir.MirSource {
	return mir.MirSource{Instance: k, Promoted: mir.NoPromoted}
}

func argPlace(i int) mir.Place { return mir.PlaceFromLocal(mir.Local(i + 1)) }

var returnPlace = mir.PlaceFromLocal(mir.ReturnPlace)

// buildThreadLocalShim builds the accessor returning the address of the
// thread local k.Def.
func buildThreadLocalShim(tcx *middle.Ctxt, k ty.InstanceKind) *mir.Body {
	def := k.Def
	span := tcx.DefSpan(def)
	si := mir.OutermostSourceInfo(span)
	blocks := []mir.BasicBlockData{{
		Statements: []mir.Statement{mir.NewAssign(si, returnPlace, &mir.ThreadLocalRef{Def: def})},
		Terminator: &mir.Terminator{SourceInfo: si, Kind: &mir.Return{}},
	}}
	locals := []mir.LocalDecl{mir.NewLocalDecl(mirutil.ThreadLocalPtrTy(tcx, def), span)}
	return newShimBody(shimSource(k), blocks, locals, 0, span)
}

// buildCloneShim builds `<selfTy as Clone>::clone`; def is Clone::clone.
func buildCloneShim(tcx *middle.Ctxt, def base.DefId, selfTy *ty.Ty) *mir.Body {
	b := newCloneShimBuilder(tcx, def, selfTy)
	dest := returnPlace
	src := argPlace(0).Deref()
	switch selfTy.Kind() {
	case ty.FnDef, ty.FnPtr:
		b.copyShim()
	case ty.Closure:
		b.tupleLikeShim(dest, src, selfTy.ClosureArgs().UpvarTys())
	case ty.CoroutineClosure:
		b.tupleLikeShim(dest, src, selfTy.CoroutineClosureArgs().UpvarTys())
	case ty.Tuple:
		b.tupleLikeShim(dest, src, selfTy.TupleFields().Slice())
	case ty.Coroutine:
		if tcx.CoroutineMovability(selfTy.DefId()) != ty.Movable {
			base.Bugf("clone shim for immovable coroutine %v", selfTy)
		}
		b.coroutineShim(dest, src, selfTy.DefId(), selfTy.Args())
	default:
		base.Bugf("clone shim for `%v` which is not `Copy` and is not an aggregate", selfTy)
	}
	return b.intoMir()
}

// cloneShimBuilder is rustc's CloneShimBuilder.
type cloneShimBuilder struct {
	tcx    *middle.Ctxt
	def    base.DefId
	locals []mir.LocalDecl
	blocks []mir.BasicBlockData
	span   base.Span
	sig    *ty.FnSig
}

func newCloneShimBuilder(tcx *middle.Ctxt, def base.DefId, selfTy *ty.Ty) *cloneShimBuilder {
	sig := tcx.FnSigInstantiated(def, ty.NewArgsFromTys(selfTy))
	span := tcx.DefSpan(def)
	return &cloneShimBuilder{tcx: tcx, def: def, locals: localDeclsForSig(sig, span), span: span, sig: sig}
}

func (b *cloneShimBuilder) intoMir() *mir.Body {
	k := ty.InstanceKind{Tag: ty.InstCloneShim, Def: b.def, Ty: b.sig.Input(0)}
	return newShimBody(shimSource(k), b.blocks, b.locals, len(b.sig.Inputs()), b.span)
}

func (b *cloneShimBuilder) sourceInfo() mir.SourceInfo { return mir.OutermostSourceInfo(b.span) }

func (b *cloneShimBuilder) block(stmts []mir.Statement, kind mir.TerminatorKind, isCleanup bool) mir.BasicBlock {
	b.blocks = append(b.blocks, mir.BasicBlockData{
		Statements: stmts,
		Terminator: &mir.Terminator{SourceInfo: b.sourceInfo(), Kind: kind},
		IsCleanup:  isCleanup,
	})
	return mir.BasicBlock(len(b.blocks) - 1)
}

// blockIndexOffset is the index of the block offset blocks after the next
// one to be created.
func (b *cloneShimBuilder) blockIndexOffset(offset int) mir.BasicBlock {
	return mir.BasicBlock(len(b.blocks) + offset)
}

func (b *cloneShimBuilder) copyShim() {
	rcvr := argPlace(0).Deref()
	b.block([]mir.Statement{mir.NewAssign(b.sourceInfo(), returnPlace, &mir.Use{Operand: mir.CopyOf(rcvr)})}, &mir.Return{}, false)
}

func (b *cloneShimBuilder) makePlace(m ty.Mutability, t *ty.Ty) mir.Place {
	d := mir.NewLocalDecl(t, b.span)
	d.Mutability = m
	b.locals = append(b.locals, d)
	return mir.PlaceFromLocal(mir.Local(len(b.locals) - 1))
}

func (b *cloneShimBuilder) makeCloneCall(dest, src mir.Place, t *ty.Ty, next, cleanup mir.BasicBlock) {
	funcTy := b.tcx.TypeOfInstantiated(b.def, ty.NewArgsFromTys(t))
	fn := mir.ConstantOf(&mir.ConstOperand{Span: b.span, Const: mir.ZeroSizedConst(funcTy)})
	refLoc := b.makePlace(ty.Immut, ty.NewImmRef(t))
	stmt := mir.NewAssign(b.sourceInfo(), refLoc, &mir.Ref{Kind: mir.BorrowShared, Place: src})
	b.block([]mir.Statement{stmt}, &mir.Call{
		Func:        fn,
		Args:        []mir.Spanned[mir.Operand]{{Node: mir.MoveOf(refLoc)}},
		Destination: dest,
		Target:      next,
		Unwind:      mir.UnwindActionCleanup(cleanup),
		CallSource:  mir.CallNormal,
		FnSpan:      b.span,
	}, false)
}

// cloneFields clones tys field by field from src into dest (2n+1 blocks)
// and returns the cleanup block dropping every cloned field.
func (b *cloneShimBuilder) cloneFields(dest, src mir.Place, target, unwind mir.BasicBlock, tys []*ty.Ty) mir.BasicBlock {
	for i, t := range tys {
		f := mir.FieldIdx(i)
		srcField := src.ProjectDeeper(mir.FieldElem(f, t))
		destField := dest.ProjectDeeper(mir.FieldElem(f, t))
		nextUnwind := b.blockIndexOffset(1)
		nextBlock := b.blockIndexOffset(2)
		b.makeCloneCall(destField, srcField, t, nextBlock, unwind)
		b.block(nil, &mir.Drop{
			Place:  destField,
			Target: unwind,
			Unwind: mir.UnwindActionTerminate(mir.TerminateInCleanup),
			Drop:   mir.NoBlock,
		}, true)
		unwind = nextUnwind
	}
	b.block(nil, &mir.Goto{Target: target}, false)
	return unwind
}

func (b *cloneShimBuilder) tupleLikeShim(dest, src mir.Place, tys []*ty.Ty) {
	if len(tys) == 0 {
		b.copyShim()
		return
	}
	b.block(nil, &mir.Goto{Target: b.blockIndexOffset(3)}, false)
	unwind := b.block(nil, &mir.UnwindResume{}, true)
	target := b.block(nil, &mir.Return{}, false)
	b.cloneFields(dest, src, target, unwind, tys)
}

func (b *cloneShimBuilder) coroutineShim(dest, src mir.Place, def base.DefId, args ty.GenericArgs) {
	cargs := ty.CoroutineArgs{Args: args}
	b.block(nil, &mir.Goto{Target: b.blockIndexOffset(3)}, false)
	unwind := b.block(nil, &mir.UnwindResume{}, true)
	sw := b.block(nil, &mir.Unreachable{}, false)
	unwind = b.cloneFields(dest, src, sw, unwind, cargs.UpvarTys())
	target := b.block(nil, &mir.Return{}, false)
	unreachable := b.block(nil, &mir.Unreachable{}, false)
	states := mirutil.CoroutineStateTys(b.tcx, def, args)
	values := make([]base.Uint128, 0, len(states))
	targets := make([]mir.BasicBlock, 0, len(states))
	for index, stateTys := range states {
		v := mir.VariantIdx(index)
		d := dest.ProjectDeeper(mir.DowncastElem("", v))
		s := src.ProjectDeeper(mir.DowncastElem("", v))
		cloneBlock := b.blockIndexOffset(1)
		start := b.block([]mir.Statement{mir.NewSetDiscriminant(b.sourceInfo(), returnPlace, v)}, &mir.Goto{Target: cloneBlock}, false)
		values = append(values, base.U128From64(uint64(index)))
		targets = append(targets, start)
		b.cloneFields(d, s, target, unwind, stateTys)
	}
	temp := b.makePlace(ty.Mut, ty.Types.U32)
	blk := &b.blocks[sw]
	blk.Statements = append(blk.Statements, mir.NewAssign(b.sourceInfo(), temp, &mir.Discriminant{Place: src}))
	blk.Terminator.Kind = &mir.SwitchInt{Discr: mir.MoveOf(temp), Targets: mir.NewSwitchTargets(values, targets, unreachable)}
}

// tyFnSig returns the signature of a fn item or fn pointer type (rustc
// Ty::fn_sig).
func tyFnSig(tcx *middle.Ctxt, t *ty.Ty) *ty.FnSig {
	switch t.Kind() {
	case ty.FnDef:
		return tcx.FnSigInstantiated(t.DefId(), t.Args())
	case ty.FnPtr:
		return t.FnSig()
	}
	base.Bugf("mirxform: fn signature of non-fn type %v", t)
	return nil
}

// buildCallShim builds a shim calling callee (or, when fnPtrTy is non-nil,
// the fn pointer receiver), first adjusting the receiver if hasRcvr.
func buildCallShim(tcx *middle.Ctxt, k ty.InstanceKind, adj adjustment, src derefSource, hasRcvr bool, fnPtrTy *ty.Ty, callee base.DefId) *mir.Body {
	var untupleArgs []*ty.Ty
	var sig *ty.FnSig
	def := k.Def
	if k.Tag == ty.InstFnPtrShim {
		untupleArgs = tyFnSig(tcx, k.Ty).Inputs()
		sig = tcx.FnSigInstantiated(def, ty.NewArgsFromTys(k.Ty, ty.NewTup(untupleArgs...)))
	} else {
		sig = tcx.FnSig(def)
	}
	if fnPtrTy != nil {
		io := append([]*ty.Ty(nil), sig.InputsAndOutput().Slice()...)
		if len(io) != 3 {
			base.Bugf("fn pointer shim signature %v", sig)
		}
		switch adj {
		case adjIdentity:
			io[0] = fnPtrTy
		case adjDeref:
			switch src {
			case derefImmRef:
				io[0] = ty.NewImmRef(fnPtrTy)
			case derefMutRef:
				io[0] = ty.NewMutRef(fnPtrTy)
			default:
				io[0] = ty.NewMutPtr(fnPtrTy)
			}
		default:
			base.Bugf("RefMut is never used with indirect calls: %v", k)
		}
		sig = sig.WithIO(ty.NewTyList(io...))
	}
	if k.Tag == ty.InstVTableShim {
		io := append([]*ty.Ty(nil), sig.InputsAndOutput().Slice()...)
		io[0] = ty.NewMutPtr(io[0])
		sig = sig.WithIO(ty.NewTyList(io...))
	}

	span := tcx.DefSpan(def)
	locals := localDeclsForSig(sig, span)
	si := mir.OutermostSourceInfo(span)
	var stmts []mir.Statement
	var rcvr mir.Operand
	if hasRcvr {
		switch adj {
		case adjIdentity:
			rcvr = mir.MoveOf(argPlace(0))
		case adjDeref:
			rcvr = mir.MoveOf(argPlace(0).Deref())
		case adjRefMut:
			locals = append(locals, mir.NewLocalDecl(ty.NewMutRef(sig.Input(0)), span).Immutable())
			refRcvr := mir.PlaceFromLocal(mir.Local(len(locals) - 1))
			stmts = append(stmts, mir.NewAssign(si, refRcvr, &mir.Ref{Kind: mir.BorrowMut, Place: argPlace(0)}))
			rcvr = mir.MoveOf(refRcvr)
		}
	}

	var fn mir.Operand
	var args []mir.Spanned[mir.Operand]
	if fnPtrTy != nil {
		fn = rcvr
	} else {
		fn = mir.ConstantOf(&mir.ConstOperand{Span: span, Const: mir.ZeroSizedConst(tcx.TypeOf(callee))})
		if hasRcvr {
			args = append(args, mir.Spanned[mir.Operand]{Node: rcvr})
		}
	}
	nIn := len(sig.Inputs())
	start, end := 0, nIn
	if hasRcvr {
		start++
	}
	if untupleArgs != nil {
		end--
	}
	for i := start; i < end; i++ {
		args = append(args, mir.Spanned[mir.Operand]{Node: mir.MoveOf(argPlace(i))})
	}
	if untupleArgs != nil {
		tuple := argPlace(nIn - 1)
		for i, t := range untupleArgs {
			args = append(args, mir.Spanned[mir.Operand]{Node: mir.MoveOf(tuple.ProjectDeeper(mir.FieldElem(mir.FieldIdx(i), t)))})
		}
	}

	refMut := hasRcvr && adj == adjRefMut
	blocks := make([]mir.BasicBlockData, 0, 5)
	block := func(stmts []mir.Statement, kind mir.TerminatorKind, isCleanup bool) {
		blocks = append(blocks, mir.BasicBlockData{Statements: stmts, Terminator: &mir.Terminator{SourceInfo: si, Kind: kind}, IsCleanup: isCleanup})
	}
	unwind := mir.UnwindAction{Kind: mir.UnwindContinue}
	if refMut {
		unwind = mir.UnwindActionCleanup(3)
	}
	block(stmts, &mir.Call{Func: fn, Args: args, Destination: returnPlace, Target: 1, Unwind: unwind, CallSource: mir.CallMisc, FnSpan: span}, false)
	if refMut {
		block(nil, &mir.Drop{Place: argPlace(0), Target: 2, Unwind: mir.UnwindAction{Kind: mir.UnwindContinue}, Drop: mir.NoBlock}, false)
	}
	block(nil, &mir.Return{}, false)
	if refMut {
		block(nil, &mir.Drop{Place: argPlace(0), Target: 4, Unwind: mir.UnwindActionTerminate(mir.TerminateInCleanup), Drop: mir.NoBlock}, true)
		block(nil, &mir.UnwindResume{}, true)
	}
	body := newShimBody(shimSource(k), blocks, locals, nIn, span)
	if sig.Abi() == ty.AbiRustCall {
		body.SpreadArg = mir.Local(nIn)
	}
	return body
}

// buildAdtCtor builds the body of the tuple-struct or tuple-variant
// constructor ctor (rustc build_adt_ctor). The body is in phase
// Runtime(Optimized) and mentions no items.
func buildAdtCtor(tcx *middle.Ctxt, ctor base.DefId) *mir.Body {
	env := tcx.TypingEnvPostAnalysis(ctor)
	sig := tcx.FnSig(ctor)
	io := sig.InputsAndOutput().Slice()
	norm := make([]*ty.Ty, len(io))
	for i, t := range io {
		norm[i] = tcx.NormalizeErasingRegions(env, t)
	}
	sig = sig.WithIO(ty.NewTyList(norm...))
	out := sig.Output()
	if out.Kind() != ty.Adt {
		base.Bugf("unexpected type for ADT ctor %v", out)
	}
	adt := out.AdtDef()
	span := tcx.DefSpan(ctor)
	locals := localDeclsForSig(sig, span)
	si := mir.OutermostSourceInfo(span)
	variant := 0
	if adt.IsEnum() {
		variant = adt.VariantIndexWithCtorId(ctor)
	}
	nf := len(adt.Variant(variant).Fields)
	ops := make([]mir.Operand, nf)
	for i := range ops {
		ops[i] = mir.MoveOf(argPlace(i))
	}
	kind := &mir.AggregateKind{Kind: mir.AggAdt, Def: adt.Did, Variant: mir.VariantIdx(variant), Args: out.Args(), ActiveField: mir.NoField}
	blocks := []mir.BasicBlockData{{
		Statements: []mir.Statement{mir.NewAssign(si, returnPlace, &mir.Aggregate{Kind: kind, Operands: ops})},
		Terminator: &mir.Terminator{SourceInfo: si, Kind: &mir.Return{}},
	}}
	body := newShimBody(mir.ItemSource(ctor), blocks, locals, len(sig.Inputs()), span)
	body.MentionedItems = []mir.Spanned[mir.MentionedItem]{}
	body.Phase = mir.PhaseRuntimeOptimized
	return body
}

// buildFnPtrAsPtrShim builds `<selfTy as FnPtr>::addr`: the fn pointer
// cast to `*const ()` and transmuted to `NonNull<Code>`.
func buildFnPtrAsPtrShim(tcx *middle.Ctxt, def base.DefId, selfTy *ty.Ty) *mir.Body {
	if selfTy.Kind() != ty.FnPtr {
		base.Bugf("expected fn ptr, found %v", selfTy)
	}
	span := tcx.DefSpan(def)
	nonnull := tcx.RequireLangItem(middle.LangItemNonNull, span)
	code := tcx.RequireLangItem(middle.LangItemCode, span)
	nonnullTy := tcx.TypeOfInstantiated(nonnull, ty.NewArgsFromTys(tcx.TypeOf(code)))
	sig := tcx.FnSigInstantiated(def, ty.NewArgsFromTys(selfTy))
	locals := localDeclsForSig(sig, span)
	si := mir.OutermostSourceInfo(span)
	rawUnitPtr := ty.NewImmPtr(ty.Types.Unit)
	locals = append(locals, mir.NewLocalDecl(rawUnitPtr, span))
	rawPtr := mir.PlaceFromLocal(mir.Local(len(locals) - 1))
	stmts := []mir.Statement{
		mir.NewAssign(si, rawPtr, &mir.Cast{Kind: mir.SimpleCast(mir.CastFnPtrToPtr), Operand: mir.MoveOf(argPlace(0)), Ty: rawUnitPtr}),
		mir.NewAssign(si, returnPlace, &mir.Cast{Kind: mir.SimpleCast(mir.CastTransmute), Operand: mir.MoveOf(rawPtr), Ty: nonnullTy}),
	}
	blocks := []mir.BasicBlockData{{Statements: stmts, Terminator: &mir.Terminator{SourceInfo: si, Kind: &mir.Return{}}}}
	k := ty.InstanceKind{Tag: ty.InstFnPtrAsPtrShim, Def: def, Ty: selfTy}
	return newShimBody(shimSource(k), blocks, locals, len(sig.Inputs()), span)
}

// buildFnPtrFromPtrShim builds `<selfTy as FnPtr>::from_ptr`: a transmute
// of the argument to selfTy.
func buildFnPtrFromPtrShim(tcx *middle.Ctxt, def base.DefId, selfTy *ty.Ty) *mir.Body {
	if selfTy.Kind() != ty.FnPtr {
		base.Bugf("expected fn ptr, found %v", selfTy)
	}
	span := tcx.DefSpan(def)
	sig := tcx.FnSigInstantiated(def, ty.NewArgsFromTys(selfTy))
	locals := localDeclsForSig(sig, span)
	si := mir.OutermostSourceInfo(span)
	stmts := []mir.Statement{
		mir.NewAssign(si, returnPlace, &mir.Cast{Kind: mir.SimpleCast(mir.CastTransmute), Operand: mir.MoveOf(argPlace(0)), Ty: selfTy}),
	}
	blocks := []mir.BasicBlockData{{Statements: stmts, Terminator: &mir.Terminator{SourceInfo: si, Kind: &mir.Return{}}}}
	k := ty.InstanceKind{Tag: ty.InstFnPtrFromPtrShim, Def: def, Ty: selfTy}
	return newShimBody(shimSource(k), blocks, locals, len(sig.Inputs()), span)
}
