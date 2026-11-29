package mirxform

import (
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// WriteMirPretty prints the MIR of every body of the root crate like
// `rustc -Zunpretty=mir` (rustc write_mir_pretty): the bodies of mir_keys
// in order, each followed by its promoteds; const fns print their
// optimized MIR and then, after `// MIR FOR CTFE`, their const-eval MIR
// (comptime fns only the latter); trivial consts print as one line.
func WriteMirPretty(tcx *middle.Ctxt) string {
	env := mirutil.PrintEnv(tcx)
	var w strings.Builder
	w.WriteString("// WARNING: This output format is intended for human consumers only\n")
	w.WriteString("// and is subject to change without notice. Knock yourself out.\n")
	w.WriteString("// HINT: See also -Z dump-mir for MIR at specific points during compilation.\n")
	for i, def := range MirKeys(tcx, tcx.Sess().Graph.Root) {
		if i > 0 {
			w.WriteString("\n")
		}
		renderBody := func(b *mir.Body) {
			w.WriteString(mir.PrintBody(env, b))
			for _, p := range tcx.PromotedMir(def) {
				w.WriteString("\n")
				w.WriteString(mir.PrintBody(env, p))
			}
		}
		switch {
		case tcx.IsConstFn(def) && tcx.IsComptime(def):
			renderBody(tcx.MirForCtfe(def))
		case tcx.IsConstFn(def):
			renderBody(tcx.OptimizedMir(def))
			w.WriteString("\n// MIR FOR CTFE\n")
			// The promoteds are shared with the optimized MIR and printed
			// once.
			w.WriteString(mir.PrintBody(env, tcx.MirForCtfe(def)))
		default:
			if v, t, ok := trivialConst(tcx, def); ok {
				w.WriteString("const " + ty.PrintStyle{ForcedImplFilenameLine: true}.DefPath(tcx, def, ty.GenericArgs{}))
				val := mir.FormatConstOperand(env, &mir.ConstOperand{Const: mir.ValConst(v, t)})
				if t.Kind() == ty.FnDef {
					// FormatConstOperand omits `const` for fn items.
					val = "const " + val
				}
				w.WriteString(": " + ty.Print(tcx, t) + " = " + val + ";\n")
				continue
			}
			renderBody(tcx.InstanceMir(ty.Item(def)))
		}
	}
	return w.String()
}

// MirKeys returns the definitions of crate c that have MIR, in rustc's
// mir_keys order: the HIR body owners except global_asm, then the by-move
// bodies of coroutine-closures' coroutines, then the constructors of tuple
// structs and tuple variants.
func MirKeys(tcx *middle.Ctxt, c base.CrateNum) []base.DefId {
	items := tcx.HirCrateItems(c)
	keys := make([]base.DefId, 0, len(items.BodyOwners))
	for _, def := range items.BodyOwners {
		if tcx.DefKind(def) != base.DefGlobalAsm {
			keys = append(keys, def)
		}
	}
	for _, def := range items.BodyOwners {
		if tcx.DefKind(def) == base.DefClosure && needsCoroutineByMoveBody(tcx, def) {
			keys = append(keys, tcx.CoroutineByMoveBodyDefId(def))
		}
	}
	for _, item := range items.FreeItems {
		switch tcx.DefKind(item) {
		case base.DefStruct, base.DefEnum:
			for _, v := range tcx.AdtDef(item).Variants {
				if v.HasCtor && v.CtorKind == base.CtorFn {
					keys = append(keys, v.CtorDef)
				}
			}
		}
	}
	return keys
}

// needsCoroutineByMoveBody reports whether the coroutine def of an async
// closure needs a separate by-move body (rustc
// needs_coroutine_by_move_body_def_id): its closure is not FnOnce.
func needsCoroutineByMoveBody(tcx *middle.Ctxt, def base.DefId) bool {
	k := tcx.CoroutineKind(def)
	if k.Tag != ty.DesugaredCoroutine || k.Source != ty.SourceClosure {
		return false
	}
	t := tcx.TypeOf(def)
	if t.Kind() != ty.Coroutine {
		return false
	}
	ck, ok := t.CoroutineArgs().KindTy().ToOptClosureKind()
	return !ok || ck != ty.ClosureFnOnce
}

// trivialConst returns the value and type of def if it is a trivial const:
// a const whose built MIR is a single block assigning a constant value (or
// another non-generic trivial const) to the return place (rustc
// trivial_const).
func trivialConst(tcx *middle.Ctxt, def base.DefId) (mir.ConstValue, *ty.Ty, bool) {
	switch tcx.DefKind(def) {
	case base.DefAssocConst, base.DefConst:
	case base.DefAnonConst:
		if tcx.AnonConstKindOf(def) == middle.AnonConstNonTypeSystemInline {
			return mir.ConstValue{}, nil, false
		}
	default:
		return mir.ConstValue{}, nil, false
	}
	if hasImpossibleClauses(tcx, def) || len(tcx.OpaqueTypesDefinedBy(def)) != 0 {
		return mir.ConstValue{}, nil, false
	}
	body := tcx.MirBuilt(def).Borrow()
	hasOpaque := false
	mir.VisitTypes(body, func(t *ty.Ty) bool {
		hasOpaque = t.HasOpaque()
		return !hasOpaque
	}, func(c *ty.Const) bool {
		hasOpaque = c.Flags()&ty.HasTyOpaque != 0
		return !hasOpaque
	})
	if hasOpaque || body.BasicBlocks.Len() != 1 {
		return mir.ConstValue{}, nil, false
	}
	bb := body.Block(mir.StartBlock)
	if len(bb.Statements) != 1 {
		return mir.ConstValue{}, nil, false
	}
	if _, ok := bb.Term().Kind.(*mir.Return); !ok {
		return mir.ConstValue{}, nil, false
	}
	place, rv, ok := bb.Statements[0].AsAssign()
	if !ok || place != mir.ReturnPlaceP {
		return mir.ConstValue{}, nil, false
	}
	use, ok := rv.(*mir.Use)
	if !ok || use.Operand.Kind != mir.OpConstant {
		return mir.ConstValue{}, nil, false
	}
	c := use.Operand.Const.Const
	switch c.Kind {
	case mir.ConstUnevaluated:
		if !c.Uneval.Args.IsEmpty() || c.Uneval.Promoted.IsSome() {
			return mir.ConstValue{}, nil, false
		}
		return trivialConst(tcx, c.Uneval.Def)
	case mir.ConstVal:
		return c.Val, c.Ty, true
	}
	return mir.ConstValue{}, nil, false
}
