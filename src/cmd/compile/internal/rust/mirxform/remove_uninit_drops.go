package mirxform

import (
	"cmd/compile/internal/rust/dataflow"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// passRemoveUninitDrops removes Drop terminators whose place is known to
// be uninitialized. It is redundant with drop elaboration but runs before
// const checking (port of rustc_mir_transform/src/remove_uninit_drops.rs).
var passRemoveUninitDrops = &pass{name: "RemoveUninitDrops", run: runRemoveUninitDrops}

func runRemoveUninitDrops(tcx *middle.Ctxt, body *mir.Body) {
	env := bodyTypingEnv(tcx, body)
	md := dataflow.GatherMoves(body, tcx, func(t *ty.Ty) bool { return tcx.NeedsDrop(env, t) })
	inits := dataflow.NewMaybeInitializedPlaces(tcx, body, md).ExcludeInactiveInOtherwise().IterateToFixpoint().Cursor(body)

	var toRemove []mir.BasicBlock
	for i, bd := range body.BasicBlocks.All() {
		d, ok := bd.Term().Kind.(*mir.Drop)
		if !ok {
			continue
		}
		bb := mir.BasicBlock(i)
		inits.SeekBeforePrimaryEffect(body.TerminatorLoc(bb))
		state := inits.Get()
		if !state.IsReachable() {
			continue
		}
		// No move path: probably a Deref; leave it alone.
		lr := md.RevLookup.Find(d.Place.AsRef())
		if !lr.Exact {
			continue
		}
		if !isNeedsDropAndInit(tcx, env, state, md, mirutil.PlaceTyOf(tcx, body.LocalDecls, d.Place).Ty, lr.Path) {
			toRemove = append(toRemove, bb)
		}
	}
	for _, bb := range toRemove {
		t := body.Block(bb).Term()
		t.Kind = &mir.Goto{Target: t.Kind.(*mir.Drop).Target}
	}
}

// isNeedsDropAndInit reports whether the value of type t at path may be
// initialized and need dropping. Only const-relevant cases are handled
// precisely.
func isNeedsDropAndInit(tcx *middle.Ctxt, env ty.TypingEnv, inits *dataflow.MaybeInitializedPlacesDomain, md *dataflow.MoveData, t *ty.Ty, mpi dataflow.MovePathIndex) bool {
	if !inits.Contains(mpi) || !tcx.NeedsDrop(env, t) {
		return false
	}
	fieldNeedsDropAndInit := func(f mir.FieldIdx, fty *ty.Ty, mpi dataflow.MovePathIndex) bool {
		child, ok := dataflow.MovePathChildrenMatching(md, mpi, func(e mir.PlaceElem) bool { return e.IsFieldTo(f) })
		if !ok {
			return tcx.NeedsDrop(env, fty)
		}
		return isNeedsDropAndInit(tcx, env, inits, md, fty, child)
	}
	switch t.Kind() {
	case ty.Adt:
		adt, args := t.AdtDef(), t.Args()
		if adt.IsUnion() || adt.IsManuallyDrop() || tcx.AdtDestructor(adt.Did) != nil {
			return true
		}
		for vi := range adt.Variants {
			variant := adt.Variant(vi)
			vmpi := mpi
			if adt.IsEnum() {
				dc, ok := dataflow.MovePathChildrenMatching(md, mpi, func(e mir.PlaceElem) bool { return e.IsDowncastTo(mir.VariantIdx(vi)) })
				if !ok {
					if variantNeedsDrop(tcx, env, args, variant) {
						return true
					}
					continue
				}
				vmpi = dc
			}
			for f := range variant.Fields {
				if fieldNeedsDropAndInit(mir.FieldIdx(f), tcx.TypeOfInstantiated(variant.Fields[f].Did, args), vmpi) {
					return true
				}
			}
		}
		return false
	case ty.Tuple:
		for f, fty := range t.TupleFields().Slice() {
			if fieldNeedsDropAndInit(mir.FieldIdx(f), fty, mpi) {
				return true
			}
		}
		return false
	}
	return true
}

func variantNeedsDrop(tcx *middle.Ctxt, env ty.TypingEnv, args ty.GenericArgs, v *ty.VariantDef) bool {
	for i := range v.Fields {
		if tcx.NeedsDrop(env, tcx.TypeOfInstantiated(v.Fields[i].Did, args)) {
			return true
		}
	}
	return false
}
