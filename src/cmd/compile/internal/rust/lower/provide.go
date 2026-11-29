package lower

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
)

// Provide registers lowering as the provider of the hir_owner query.
// resolverFor returns the [Resolver] of a crate; it is called for every
// owner lowered and must be cheap and safe for concurrent use.
func Provide(resolverFor func(tcx *middle.Ctxt, krate base.CrateNum) Resolver) {
	middle.HirOwnerQuery.Provide(func(tcx *middle.Ctxt, def base.DefId) *hir.OwnerInfo {
		return LowerOwner(tcx, resolverFor(tcx, def.Krate), def)
	})
}
