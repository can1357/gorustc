package mirxform

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// buildDropShim builds the drop glue of t (rustc build_drop_shim); def is
// core::ptr::drop_glue. A nil t gives the empty, polymorphic glue. Arrays
// delegate to the glue of the corresponding slice.
func buildDropShim(tcx *middle.Ctxt, def base.DefId, t *ty.Ty, env ty.TypingEnv) *mir.Body {
	if t != nil && t.IsCoroutine() {
		base.Bugf("build_drop_shim on coroutine %v", t)
	}
	args := tcx.IdentityArgs(def)
	if t != nil {
		args = ty.NewArgsFromTys(t)
	}
	sig := tcx.FnSigInstantiated(def, args)
	span := tcx.DefSpan(def)
	si := mir.OutermostSourceInfo(span)

	const returnBlock mir.BasicBlock = 1
	blocks := make([]mir.BasicBlockData, 0, 2)
	block := func(k mir.TerminatorKind) mir.BasicBlock {
		blocks = append(blocks, mir.BasicBlockData{Terminator: &mir.Terminator{SourceInfo: si, Kind: k}})
		return mir.BasicBlock(len(blocks) - 1)
	}
	if t != nil {
		block(&mir.Goto{Target: returnBlock})
	}
	ret := block(&mir.Return{})
	blocks[ret].Statements = append(blocks[ret].Statements,
		mir.NewAssign(si, returnPlace, &mir.Use{Operand: mir.ZeroSizedConstant(ty.Types.Unit, span)}))

	source := shimSource(ty.InstanceKind{Tag: ty.InstDropGlue, Def: def, Ty: t})
	body := newShimBody(source, blocks, localDeclsForSig(sig, span), len(sig.Inputs()), span)
	if t == nil {
		return body
	}

	dropeePtr := argPlace(0)
	if t.Kind() == ty.Array {
		sliceTy := ty.NewSlice(t.Elem())
		mutSliceTy := ty.NewMutRef(sliceTy)
		body.LocalDecls = append(body.LocalDecls, mir.NewLocalDecl(mutSliceTy, span))
		erased := mir.PlaceFromLocal(mir.Local(len(body.LocalDecls) - 1))
		start := &body.BasicBlocks.Mut()[mir.StartBlock]
		start.Statements = append(start.Statements, mir.NewAssign(si, erased, &mir.Cast{
			Kind:    mir.PointerCoercionCast(ty.PointerCoercion{Kind: ty.Unsize}, mir.CoercionImplicit),
			Operand: mir.MoveOf(dropeePtr),
			Ty:      mutSliceTy,
		}))
		start.Terminator = &mir.Terminator{SourceInfo: si, Kind: &mir.Call{
			Func:        mirutil.FunctionHandle(tcx, def, ty.NewArgsFromTys(sliceTy), span),
			Args:        []mir.Spanned[mir.Operand]{{Node: mir.MoveOf(erased), Span: span}},
			Destination: returnPlace,
			Target:      returnBlock,
			Unwind:      mir.UnwindAction{Kind: mir.UnwindContinue},
			CallSource:  mir.CallMisc,
			FnSpan:      span,
		}}
		return body
	}
	e := &dropShimElaborator{b: body, p: mir.NewMirPatch(body), t: tcx, env: env}
	resume := e.p.ResumeBlock()
	elaborateDrop[struct{}](e, si, dropeePtr.Deref(), struct{}{}, returnBlock, unwindTo(resume), mir.StartBlock, mir.NoBlock)
	e.p.Apply(body)
	return body
}

// dropShimElaborator elaborates the drop of a whole value in a drop shim
// (rustc DropShimElaborator): the top-level drop is open, every field drop
// calls the field's own glue, and there are no drop flags.
type dropShimElaborator struct {
	b   *mir.Body
	p   *mir.MirPatch
	t   *middle.Ctxt
	env ty.TypingEnv
}

func (e *dropShimElaborator) patch() *mir.MirPatch    { return e.p }
func (e *dropShimElaborator) body() *mir.Body         { return e.b }
func (e *dropShimElaborator) tcx() *middle.Ctxt       { return e.t }
func (e *dropShimElaborator) typingEnv() ty.TypingEnv { return e.env }
func (e *dropShimElaborator) allowAsyncDrops() bool   { return false }
func (e *dropShimElaborator) getDropFlag(struct{}) (mir.Operand, bool) {
	return mir.Operand{}, false
}
func (e *dropShimElaborator) dropFlagsFor(struct{}, dropFlagMode) []mir.Place { return nil }
func (e *dropShimElaborator) fieldSubpath(struct{}, mir.FieldIdx) (struct{}, bool) {
	return struct{}{}, false
}
func (e *dropShimElaborator) derefSubpath(struct{}) (struct{}, bool) { return struct{}{}, false }
func (e *dropShimElaborator) downcastSubpath(struct{}, mir.VariantIdx) (struct{}, bool) {
	return struct{}{}, true
}
func (e *dropShimElaborator) arraySubpath(struct{}, uint64, uint64) (struct{}, bool) {
	return struct{}{}, false
}

func (e *dropShimElaborator) dropStyle(_ struct{}, mode dropFlagMode) dropStyle {
	if mode == dropFlagShallow {
		return dropStyleStatic
	}
	return dropStyleOpen
}
