package traits

import (
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// coherenceCrates maps a coherence-mode inference context to the crate
// whose impls are being checked: the "local crate" of knowability (the
// whole program is compiled at once, so locality is relative to the impls
// under check). Entries live for the duration of one overlap check.
var coherenceCrates sync.Map // *infer.InferCtxt -> base.CrateNum

func withCoherenceCrate(infcx *infer.InferCtxt, krate base.CrateNum) func() {
	coherenceCrates.Store(infcx, krate)
	return func() { coherenceCrates.Delete(infcx) }
}

// coherenceLocalCrate returns the crate under coherence check of infcx.
func coherenceLocalCrate(infcx *infer.InferCtxt) (base.CrateNum, bool) {
	v, ok := coherenceCrates.Load(infcx)
	if !ok {
		return 0, false
	}
	return v.(base.CrateNum), true
}

// isKnowable reports whether all impls that could apply to the obligation
// are known in coherence mode (rustc is_knowable of the intercrate
// selection context): a downstream crate may implement a trait ref with
// inference variables in local positions, and an upstream crate may add
// impls of a remote non-fundamental trait for types it can own.
func (s *SelectionContext) isKnowable(st *traitObligationStack) bool {
	if s.typingMode().Kind != ty.TypingCoherence {
		return true
	}
	local, ok := coherenceLocalCrate(s.infcx)
	if !ok {
		return true
	}
	tp := resolve(s.infcx, st.obligation.Predicate).Trait()
	return traitRefIsKnowable(s.tcx, s.infcx, tp.TraitRef, local)
}

// traitRefIsKnowable is rustc trait_ref_is_knowable.
func traitRefIsKnowable(tcx *middle.Ctxt, infcx *infer.InferCtxt, tr ty.TraitRef, local base.CrateNum) bool {
	if orphanCheckTraitRef(tcx, infcx, tr, true, local) {
		// A downstream or cousin crate may implement it.
		return false
	}
	if tr.Def.Krate == local || tcx.TraitDef(tr.Def).IsFundamental {
		return true
	}
	// A remote non-fundamental trait: only knowable if this crate owns the
	// trait ref.
	return orphanCheckTraitRef(tcx, infcx, tr, false, local)
}

type orphanExit uint8

const (
	orphanContinue orphanExit = iota
	orphanLocalTy
	orphanUncovered
)

// orphanCheckTraitRef reports whether the crate (a remote crate if remote,
// else local) may implement tr under the orphan rules (rustc
// orphan_check_trait_ref in OrphanCheckMode::Proper). Type parameters
// (gorustc's stand-ins for placeholders) count as inference variables.
func orphanCheckTraitRef(tcx *middle.Ctxt, infcx *infer.InferCtxt, tr ty.TraitRef, remote bool, local base.CrateNum) bool {
	isLocal := func(d base.DefId) bool { return !remote && d.Krate == local }
	var visit func(t *ty.Ty) orphanExit
	visitArgs := func(args ty.GenericArgs) orphanExit {
		for _, a := range args.Slice() {
			if a.IsType() {
				if r := visit(a.Ty()); r != orphanContinue {
					return r
				}
			}
		}
		return orphanContinue
	}
	uncoveredOrLocal := func() orphanExit {
		if remote {
			return orphanLocalTy
		}
		return orphanUncovered
	}
	visit = func(t *ty.Ty) orphanExit {
		t = infcx.ShallowResolve(t)
		switch t.Kind() {
		case ty.Infer, ty.Param:
			return uncoveredOrLocal()
		case ty.Alias:
			if t.Flags()&(ty.HasTyInfer|ty.HasTyParam) != 0 {
				return uncoveredOrLocal()
			}
			return orphanContinue
		case ty.Ref:
			return visit(t.Elem())
		case ty.Adt:
			a := t.AdtDef()
			switch {
			case isLocal(a.Did):
				return orphanLocalTy
			case a.IsFundamental() && a.IsBox():
				return visit(t.Args().TypeAt(0))
			case a.IsFundamental():
				return visitArgs(t.Args())
			}
			return orphanContinue
		case ty.Foreign:
			if isLocal(t.DefId()) {
				return orphanLocalTy
			}
			return orphanContinue
		case ty.Dynamic:
			if p, ok := t.Preds().PrincipalDefId(); ok && isLocal(p) {
				return orphanLocalTy
			}
			return orphanContinue
		case ty.Error:
			return orphanLocalTy
		case ty.FnDef, ty.Closure, ty.CoroutineClosure, ty.Coroutine, ty.CoroutineWitness:
			base.Bugf("traits: unnameable type %v in coherence", t)
		}
		return orphanContinue
	}
	return visitArgs(tr.Args) == orphanLocalTy
}
