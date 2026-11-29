package tyutil

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/traits"
	"cmd/compile/internal/rust/ty"
)

// Impossible predicates (rustc_trait_selection/src/traits/mod.rs).

func init() {
	providers = append(providers, func() {
		middle.InstantiateAndCheckImpossibleClausesQuery.Provide(instantiateAndCheckImpossibleClauses)
		middle.IsImpossibleAssociatedItemQuery.Provide(isImpossibleAssociatedItem)
		middle.ImpossibleClausesQuery.Provide(impossibleClauses)
	})
}

// instantiateAndCheckImpossibleClauses reports whether the where clauses
// of key.Def instantiated with key.Args, plus the trait ref for trait
// items, cannot hold; clauses still mentioning parameters are skipped
// (rustc instantiate_and_check_impossible_clauses).
func instantiateAndCheckImpossibleClauses(tcx *middle.Ctxt, key middle.DefArgs) bool {
	var clauses []*ty.Predicate
	for _, sp := range tcx.PredicatesOf(key.Def).Instantiate(tcx, key.Args) {
		clauses = append(clauses, sp.Pred)
	}
	// Check trait fulfillment specifically, so that resolving associated
	// items does not fail.
	if trait, ok := tcx.TraitOfAssoc(key.Def); ok {
		clauses = append(clauses, ty.TraitRefFromAssoc(tcx, trait, key.Args).ToPredicate())
	}
	kept := clauses[:0]
	for _, c := range clauses {
		if !c.HasParam() {
			kept = append(kept, c)
		}
	}
	return tcx.ImpossibleClauses(ty.NewClauses(kept...))
}

func impossibleClauses(tcx *middle.Ctxt, c ty.Clauses) bool {
	return traits.ImpossiblePredicates(tcx, c.Slice())
}

func isImpossibleAssociatedItem(tcx *middle.Ctxt, key [2]base.DefId) bool {
	return traits.ImpossibleAssociatedItemRaw(tcx, key[0], key[1])
}
