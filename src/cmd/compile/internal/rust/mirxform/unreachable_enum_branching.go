package mirxform

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// passUnreachableEnumBranching sends the switch targets of uninhabited or
// nonexistent enum variants to `unreachable`, and turns an `otherwise`
// that can only be one variant into that variant's target (rustc
// unreachable_enum_branching.rs UnreachableEnumBranching).
var passUnreachableEnumBranching = &pass{name: "UnreachableEnumBranching", run: unreachableEnumBranching, policy: mirOptLevelAtLeast(1)}

// switchedOnEnumType returns the enum type whose discriminant bb's
// SwitchInt switches on, read by the statement just before it (rustc
// get_switched_on_type).
func switchedOnEnumType(tcx *middle.Ctxt, body *mir.Body, d *mir.BasicBlockData) *ty.Ty {
	sw, ok := d.Term().Kind.(*mir.SwitchInt)
	if !ok || sw.Discr.Kind != mir.OpMove {
		return nil
	}
	local, ok := sw.Discr.Place.AsLocal()
	if !ok || len(d.Statements) == 0 {
		return nil
	}
	s := &d.Statements[len(d.Statements)-1]
	if s.Kind != mir.StmtAssign {
		return nil
	}
	dr, ok := s.Rvalue.(*mir.Discriminant)
	if l, isLocal := s.Place.AsLocal(); !ok || !isLocal || l != local {
		return nil
	}
	t := mirutil.PlaceTyOf(tcx, body.LocalDecls, dr.Place).Ty
	if t.IsEnum() {
		return t
	}
	return nil
}

// variantDiscriminants returns the discriminants of the inhabited
// variants of the enum t with layout l (rustc variant_discriminants).
func variantDiscriminants(tcx *middle.Ctxt, l layout.TyAndLayout, t *ty.Ty) map[base.Uint128]struct{} {
	res := map[base.Uint128]struct{}{}
	switch l.Variants.Kind {
	case layout.VariantsEmpty:
		// Uninhabited: no valid discriminant.
	case layout.VariantsSingle:
		res[mirutil.EnumDiscriminants(tcx, t.AdtDef())[l.Variants.Index].Val] = struct{}{}
	case layout.VariantsMultiple:
		discrs := mirutil.EnumDiscriminants(tcx, t.AdtDef())
		for i := range l.Variants.List {
			if !l.Variants.List[i].Uninhabited {
				res[discrs[i].Val] = struct{}{}
			}
		}
	}
	return res
}

func unreachableEnumBranching(tcx *middle.Ctxt, body *mir.Body) {
	env := bodyTypingEnv(tcx, body)
	patch := mir.NewMirPatch(body)
	var unreachableTargets []int
	blocks := body.BasicBlocks.All()
	for i := range blocks {
		bb := mir.BasicBlock(i)
		d := &blocks[i]
		if d.IsCleanup {
			continue
		}
		discrTy := switchedOnEnumType(tcx, body, d)
		if discrTy == nil {
			continue
		}
		var allowed map[base.Uint128]struct{}
		if l, err := tcx.LayoutOf(env, discrTy); err == nil {
			// The allowed variants are the inhabited ones.
			allowed = variantDiscriminants(tcx, l, discrTy)
		} else {
			// With generics the variants are still known.
			allowed = map[base.Uint128]struct{}{}
			for _, dc := range mirutil.EnumDiscriminants(tcx, discrTy.AdtDef()) {
				allowed[dc.Val] = struct{}{}
			}
		}

		unreachableTargets = unreachableTargets[:0]
		sw := d.Term().Kind.(*mir.SwitchInt)
		for idx, v := range sw.Targets.Values {
			if _, ok := allowed[v]; ok {
				delete(allowed, v)
			} else {
				unreachableTargets = append(unreachableTargets, idx)
			}
		}

		// If exactly the variants without a branch reach otherwise, and
		// there is at most one, otherwise becomes that variant's branch
		// and otherwise becomes unreachable.
		replaceOtherwise := len(allowed) <= 1 && !isEmptyUnreachable(body.Block(sw.Targets.Otherwise()))
		if len(unreachableTargets) == 0 && !replaceOtherwise {
			continue
		}

		unreachableBlock := patch.UnreachableNoCleanupBlock()
		targets := mir.SwitchTargets{
			Values:  append([]base.Uint128(nil), sw.Targets.Values...),
			Targets: append([]mir.BasicBlock(nil), sw.Targets.Targets...),
		}
		if replaceOtherwise {
			if len(allowed) == 1 {
				for last := range allowed {
					targets.AddTarget(last, targets.Otherwise())
				}
			}
			unreachableTargets = append(unreachableTargets, len(targets.Values))
		}
		for _, idx := range unreachableTargets {
			targets.Targets[idx] = unreachableBlock
		}
		patch.PatchTerminator(bb, &mir.SwitchInt{Discr: mir.CloneOperand(sw.Discr), Targets: targets})
	}
	patch.Apply(body)
}
