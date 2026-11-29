package mirxform

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// remapMirForConstEvalSelect replaces every call
// `const_eval_select(args_tuple, called_in_const, called_at_rt)` in body by
// a direct call of called_in_const (isConst: the body is evaluated at
// compile time, hir::Constness::Const) or called_at_rt, with the tuple
// spread into separate arguments (rustc remap_mir_for_const_eval_select).
func remapMirForConstEvalSelect(tcx *middle.Ctxt, body *mir.Body, isConst bool) {
	blocks := body.BasicBlocks.Mut()
	for i := range blocks {
		bb := &blocks[i]
		term := bb.Term()
		call, ok := term.Kind.(*mir.Call)
		if !ok || call.Func.Kind != mir.OpConstant {
			continue
		}
		fty := call.Func.Const.Ty()
		if fty.Kind() != ty.FnDef || !tcx.IsIntrinsic(fty.DefId(), "const_eval_select") {
			continue
		}
		if len(call.Args) != 3 {
			base.Bugf("mirxform: const_eval_select called with %d arguments", len(call.Args))
		}
		tupled, calledInConst, calledAtRt := call.Args[0].Node, call.Args[1].Node, call.Args[2].Node
		tupleTy := mirutil.OperandTy(tcx, body.LocalDecls, &tupled)
		fields := tupleTy.TupleFields().Slice()
		fn := calledAtRt
		if isConst {
			// Using const_eval_select in always-const code is useful in
			// macros that may be used in `const fn` or in const items.
			fn = calledInConst
		}
		var place mir.Place
		kind := mir.OpMove
		switch tupled.Kind {
		case mir.OpConstant, mir.OpRuntimeChecks:
			// There is no good way of extracting a tuple field from a
			// constant, so store it in a temporary and project from that.
			l := mir.Local(len(body.LocalDecls))
			body.LocalDecls = append(body.LocalDecls, mir.NewLocalDecl(tupleTy, call.FnSpan))
			bb.Statements = append(bb.Statements, mir.NewAssign(mir.OutermostSourceInfo(call.FnSpan),
				mir.PlaceFromLocal(l), &mir.Use{Operand: mir.CloneOperand(tupled)}))
			place = mir.PlaceFromLocal(l)
		default:
			place, kind = tupled.Place, tupled.Kind
		}
		args := make([]mir.Spanned[mir.Operand], len(fields))
		for f, ft := range fields {
			args[f] = mir.Spanned[mir.Operand]{Node: mir.Operand{Kind: kind, Place: place.ProjectDeeper(mir.FieldElem(mir.FieldIdx(f), ft))}}
		}
		term.Kind = &mir.Call{
			Func:        fn,
			Args:        args,
			Destination: call.Destination,
			Target:      call.Target,
			Unwind:      call.Unwind,
			CallSource:  mir.CallMisc,
			FnSpan:      call.FnSpan,
		}
	}
}
