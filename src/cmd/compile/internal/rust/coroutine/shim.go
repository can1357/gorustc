package coroutine

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// ConstructCoroutineInClosureShim builds the body of the
// ConstructCoroutineInClosureShim instance k: `<coroutine-closure as
// FnOnce/FnMut/Fn>::call_*`, which builds the by-move coroutine from the
// call's arguments and the closure's upvars (rustc
// build_construct_coroutine_by_move_shim). k.Def is the coroutine-closure,
// k.Flag says whether the receiver is taken by reference. The body is not
// optimized: mir_shims runs the shim passes on it.
func ConstructCoroutineInClosureShim(tcx *middle.Ctxt, k ty.InstanceKind) *mir.Body {
	closureDef, byRef := k.Def, k.Flag
	selfTy := tcx.TypeOf(closureDef)
	if selfTy.Kind() != ty.CoroutineClosure {
		base.Bugf("coroutine: ConstructCoroutineInClosureShim of non-coroutine-closure %v", selfTy)
	}
	args := selfTy.Args().AsCoroutineClosure()
	selfPlace := mir.PlaceFromLocal(1)
	// An ABI-compatible `&Self` receiver suffices even where the
	// signature takes `&mut self`: fields are copied out of it.
	if byRef {
		selfPlace = selfPlace.Deref()
		selfTy = ty.NewImmRef(selfTy)
	}

	ccSig := args.CoroutineClosureSig()
	coroutineTy := ccSig.ToCoroutineGivenKindAndUpvars(args.ParentArgs(), tcx.CoroutineForClosure(closureDef),
		ty.ClosureFnOnce, args.TupledUpvarsTy(), args.CoroutineCapturesByRefTy())
	inputs := append([]*ty.Ty{selfTy}, ccSig.TupledInputsTy.TupleFields().Slice()...)
	sig := ty.NewFnSig(inputs, coroutineTy, ccSig.Sig.CVariadic(), ccSig.Sig.Safety(), ccSig.Sig.Abi())

	span := tcx.DefSpan(closureDef)
	locals := make([]mir.LocalDecl, 0, len(inputs)+1)
	locals = append(locals, mir.NewLocalDecl(sig.Output(), span))
	for _, t := range sig.Inputs() {
		locals = append(locals, mir.NewLocalDecl(t, span).Immutable())
	}

	// Move the closure arguments, then the upvars.
	var fields []mir.Operand
	for i := 1; i < len(inputs); i++ {
		fields = append(fields, mir.MoveOf(mir.PlaceFromLocal(mir.Local(i+1))))
	}
	for i, t := range args.UpvarTys() {
		f := selfPlace.ProjectDeeper(mir.FieldElem(mir.FieldIdx(i), t))
		if byRef {
			// Only immutable references can be captured when there is an
			// Fn instance; they are Copy.
			fields = append(fields, mir.CopyOf(f))
		} else {
			fields = append(fields, mir.MoveOf(f))
		}
	}

	si := mir.OutermostSourceInfo(span)
	rv := &mir.Aggregate{
		Kind:     &mir.AggregateKind{Kind: mir.AggCoroutine, Def: coroutineTy.DefId(), Args: coroutineTy.Args(), ActiveField: mir.NoField},
		Operands: fields,
	}
	blocks := []mir.BasicBlockData{{
		Statements: []mir.Statement{mir.NewAssign(si, mir.ReturnPlaceP, rv)},
		Terminator: &mir.Terminator{SourceInfo: si, Kind: &mir.Return{}},
	}}
	scopes := []mir.SourceScopeData{{Span: span, ParentScope: mir.NoSourceScope, InlinedParentScope: mir.NoSourceScope}}
	b := mir.NewBody(mir.MirSource{Instance: k}, blocks, scopes, locals, len(inputs), nil, span, nil)
	b.RequiredConsts = []mir.ConstOperand{}
	return b
}
