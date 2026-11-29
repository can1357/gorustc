package mirxform

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// passImpossibleClauses replaces the body of an item whose where clauses
// can never hold (`fn f() where String: Copy`, allowed by
// `#![feature(trivial_bounds)]`) by a single `unreachable`, since passes
// and codegen cannot make sense of such bodies (rustc ImpossibleClauses).
// Only global clauses are checked: clauses mentioning generic parameters
// could hold for some instantiation.
var passImpossibleClauses = &pass{name: "ImpossibleClauses", run: impossibleClauses, policy: optionalTrue}

func impossibleClauses(tcx *middle.Ctxt, body *mir.Body) {
	if !hasImpossibleClauses(tcx, body.Source.DefId()) {
		return
	}
	// Clear the body to only contain a single `unreachable` statement.
	blocks := body.BasicBlocks.Mut()[:1]
	blocks[0].Statements = nil
	blocks[0].Term().Kind = &mir.Unreachable{}
	body.BasicBlocks.SetBlocks(blocks)
	body.VarDebugInfo = nil
	body.LocalDecls = body.LocalDecls[:body.ArgCount+1]
}

// hasImpossibleClauses reports whether the where clauses of def can never
// hold (rustc has_impossible_clauses).
func hasImpossibleClauses(tcx *middle.Ctxt, def base.DefId) bool {
	clauses := tcx.PredicatesOf(def).InstantiateIdentity(tcx)

	// Some `Sized` clauses that mention local generics are still
	// impossible for every instantiation, e.g. `dyn Trait<T>: Sized`.
	if sized, ok := tcx.LangItem(middle.LangItemSized); ok {
		for _, c := range clauses {
			if hasStructurallyImpossibleSizedClause(tcx, sized, c.Pred) {
				return true
			}
		}
	}

	// Only consider global clauses, and skip clauses that refer to alias
	// constants as they cause cycles.
	var global []*ty.Predicate
	for _, c := range clauses {
		if c.Pred.Flags()&(ty.HasFreeLocalNames|ty.HasCtProjection) == 0 {
			global = append(global, c.Pred)
		}
	}
	if len(global) == 0 {
		return false
	}
	elaborated := middle.Elaborate(tcx, global)
	for _, c := range elaborated {
		if c.Flags()&ty.HasError != 0 {
			return true
		}
	}
	return tcx.ImpossibleClauses(ty.NewClauses(elaborated...))
}

// hasStructurallyImpossibleSizedClause reports whether c is `T: Sized`
// for a type that is unsized whatever its parameters are.
func hasStructurallyImpossibleSizedClause(tcx *middle.Ctxt, sized base.DefId, c *ty.Predicate) bool {
	tp, ok := c.AsTrait()
	return ok && tp.Polarity == ty.Positive && tp.Def() == sized && isStructurallyUnsized(tcx, tp.SelfTy())
}

// isStructurallyUnsized reports whether t is unsized independently of
// its generic parameters.
func isStructurallyUnsized(tcx *middle.Ctxt, t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Str, ty.Slice, ty.Dynamic, ty.Foreign:
		return true
	case ty.Tuple:
		f := t.TupleFields()
		return f.Len() > 0 && isStructurallyUnsized(tcx, f.At(f.Len()-1))
	case ty.Adt:
		c := tcx.AdtSizednessConstraint(t.DefId(), middle.SizedTrait)
		return c != nil && isStructurallyUnsized(tcx, ty.Instantiate(c, t.Args()))
	}
	return false
}
