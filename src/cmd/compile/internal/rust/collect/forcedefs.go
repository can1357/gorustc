package collect

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
)

// ForceCrateDefs creates every lazily-created definition of crate c, so the
// def table of c is closed afterwards: no later query (in this session or in
// a downstream session reading c's metadata) allocates a DefIndex in c.
// The metadata encoder must call it before any other analysis of the crate;
// otherwise queries run earlier may have allocated the lazy defs in a
// different order.
//
// Definition creators reachable from collect (non-test code), as of writing:
//   - middle.(*Ctxt).CreateDef in createTraitRpitit (assoc.go): the
//     synthesized RPITIT associated type of a trait method, parent = trait;
//   - middle.(*Ctxt).CreateDef in createImplRpitit (assoc.go): the matching
//     associated type of a trait impl, parent = impl (so forcing an impl of
//     an upstream trait creates defs only in the impl's crate; the upstream
//     trait's defs are forced by its own crate).
//
// (middle.(*Ctxt).CreateCrateRoot is the only other creator in middle and
// is not used by collect.) Both creators run only from
// associatedTypesForImplTraitsInTraitOrImpl under the per-trait/impl
// rpititOnce guard, which makes an impl force its trait first.
//
// Traits and trait impls are visited in HirCrateItems(c).FreeItems order,
// sequentially on the calling goroutine, so the DefIndex allocation order is
// a pure function of the crate.
func ForceCrateDefs(tcx *middle.Ctxt, c base.CrateNum) {
	for _, d := range tcx.HirCrateItems(c).FreeItems {
		dd := tcx.DefData(d)
		if dd.Kind == base.DefTrait || dd.Kind == base.DefImpl && dd.ImplOfTrait {
			tcx.AssociatedTypesForImplTraitsInTraitOrImpl(d)
		}
	}
}
