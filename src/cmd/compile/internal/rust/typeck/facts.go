package typeck

import (
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Cross-body facts (perf-design §3.6, C10): the parts of a typeck root's
// results other bodies read through type_of. typeck_facts serves them from
// the facts cache when the root's recorded inputs are unchanged, so those
// readers do not type-check the root; otherwise it type-checks the root,
// extracts the facts and stores them with the inputs the type check
// recorded.

// typeckFacts is the typeck_facts provider.
func typeckFacts(tcx *middle.Ctxt, root base.DefId) *middle.TypeckFacts {
	c := tcx.TypeckFactsCache()
	if c != nil {
		if f, deps, ok := c.Lookup(tcx, root); ok {
			tcx.AddDeps(deps)
			return f
		}
	}
	var f *middle.TypeckFacts
	deps := tcx.Recording(func() { f = extractTypeckFacts(tcx, root, tcx.Typeck(root)) })
	if c != nil && deps.Complete() {
		c.Store(tcx, root, f, deps)
	}
	return f
}

// extractTypeckFacts collects the facts of root from its results: the
// hidden types it records, the types of its closure-like defs and the
// types its type check fed to anon consts in its body.
func extractTypeckFacts(tcx *middle.Ctxt, root base.DefId, r *ty.TypeckResults) *middle.TypeckFacts {
	f := &middle.TypeckFacts{}
	for _, h := range r.HiddenTypes {
		f.HiddenTypes = append(f.HiddenTypes, middle.DefType{Def: h.Def, Ty: h.Ty})
	}
	nodes := tcx.HirOwnerNodes(r.HirOwner)
	for l := 1; l < nodes.NumNodes(); l++ { // 0 is the owner node
		switch n := nodes.NodeAt(hir.ItemLocalId(l)).(type) {
		case *hir.Expr:
			if c, ok := n.Kind.(*hir.Closure); ok && tcx.TypeckRoot(c.DefId) == root {
				f.Types = append(f.Types, middle.DefType{Def: c.DefId, Ty: r.NodeType(n.HirId)})
			}
		case *hir.AnonConst:
			// Only const arguments get their types fed by lowering (array
			// lengths and repeat counts are typed by collect itself).
			if _, isArg := nodes.NodeAt(nodes.ParentAt(hir.ItemLocalId(l))).(*hir.ConstArg); !isArg || bodyRootOf(tcx, n.HirId) != root {
				continue
			}
			if t, ok := middle.TypeOfQuery.Peek(tcx, n.DefId); ok {
				f.Types = append(f.Types, middle.DefType{Def: n.DefId, Ty: t})
			}
		}
	}
	sortDefTypes(f.HiddenTypes)
	sortDefTypes(f.Types)
	return f
}

// bodyRootOf returns the typeck root of the nearest body enclosing id (the
// body whose type check lowers a const argument at id), NoDef if none.
func bodyRootOf(tcx *middle.Ctxt, id hir.HirId) base.DefId {
	inBody := false
	for _, n := range tcx.HirParentIter(id) {
		if owner, _, ok := hir.AssociatedBody(n); ok {
			// A closure's declaration is lowered by the enclosing type
			// check; an item's signature is not.
			if _, isClosure := n.(*hir.Expr); inBody || isClosure {
				return tcx.TypeckRoot(owner)
			}
			return base.NoDef
		}
		switch n.(type) {
		case *hir.Expr, *hir.Stmt, *hir.LetStmt, *hir.Block, *hir.Pat, *hir.Arm:
			inBody = true
		}
	}
	return base.NoDef
}

func sortDefTypes(l []middle.DefType) {
	slices.SortFunc(l, func(a, b middle.DefType) int { return middle.CompareDefIds(a.Def, b.Def) })
}
