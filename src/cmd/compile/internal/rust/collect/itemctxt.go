package collect

import (
	"math"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// ItemCtxt lowers the signature of one item: its generics, predicates,
// field and fn types (rustc ItemCtxt). It does no inference: `_` in an item
// signature is invalid.
type ItemCtxt struct {
	tcx  *middle.Ctxt
	item base.DefId
}

// NewItemCtxt returns the lowering context of item.
func NewItemCtxt(tcx *middle.Ctxt, item base.DefId) *ItemCtxt {
	return &ItemCtxt{tcx: tcx, item: item}
}

var _ HirTyLowerer = (*ItemCtxt)(nil)

// Tcx implements HirTyLowerer.
func (c *ItemCtxt) Tcx() *middle.Ctxt { return c.tcx }

// ItemDefId implements HirTyLowerer.
func (c *ItemCtxt) ItemDefId() base.DefId { return c.item }

// TyInfer implements HirTyLowerer: placeholders are not allowed in item
// signatures.
func (c *ItemCtxt) TyInfer(_ *ty.GenericParamDef, span base.Span) *ty.Ty {
	base.Bugf("collect: the placeholder `_` is not allowed within types on item signatures (%v)", span)
	return nil
}

// CtInfer implements HirTyLowerer.
func (c *ItemCtxt) CtInfer(_ *ty.GenericParamDef, span base.Span) *ty.Const {
	base.Bugf("collect: the placeholder `_` is not allowed within consts on item signatures (%v)", span)
	return nil
}

// RegisterTraitAscriptionBounds implements HirTyLowerer.
func (c *ItemCtxt) RegisterTraitAscriptionBounds(_ []ty.SpannedPredicate, _ hir.HirId, span base.Span) {
	base.Bugf("collect: trait ascription type not allowed here (%v)", span)
}

// ProbeTyParamBounds implements HirTyLowerer through type_param_predicates.
func (c *ItemCtxt) ProbeTyParamBounds(_ base.Span, param base.DefId, name string) []ty.SpannedPredicate {
	return c.tcx.TypeParamPredicates(c.item, param, name)
}

// SelectInherentAssocCandidates implements HirTyLowerer with a deep-reject
// filter treating the impl's parameters as inference variables.
func (c *ItemCtxt) SelectInherentAssocCandidates(_ base.Span, selfTy *ty.Ty, cands []InherentAssocCandidate) []InherentAssocCandidate {
	selfTy = ExpandFreeAliasTys(c.tcx, selfTy)
	var out []InherentAssocCandidate
	for _, cand := range cands {
		implTy := ExpandFreeAliasTys(c.tcx, c.tcx.TypeOf(cand.Impl))
		if ty.RelateRigidInfer.TypesMayUnifyWithDepth(selfTy, implTy, math.MaxInt) {
			out = append(out, cand)
		}
	}
	return out
}

// LowerAssocItemPath implements HirTyLowerer: there are no late-bound
// variables, so the trait ref's arguments are used directly.
func (c *ItemCtxt) LowerAssocItemPath(span base.Span, item base.DefId, seg *hir.PathSegment, tr ty.TraitRef) (base.DefId, ty.GenericArgs) {
	return item, LowerGenericArgsOfAssocItem(c, span, item, seg, tr.Args)
}

// LowerFnSig implements HirTyLowerer.
func (c *ItemCtxt) LowerFnSig(decl *hir.FnDecl, _ *hir.Generics, _ hir.HirId, _ *hir.Ty) ([]*ty.Ty, *ty.Ty) {
	inputs := make([]*ty.Ty, len(decl.Inputs))
	for i, a := range decl.Inputs {
		inputs[i] = LowerTy(c, a)
	}
	out := ty.Types.Unit
	if decl.Output.Ty != nil {
		out = LowerTy(c, decl.Output.Ty)
	}
	return inputs, out
}

// ProbeAdt implements HirTyLowerer.
func (c *ItemCtxt) ProbeAdt(_ base.Span, t *ty.Ty) *ty.AdtDef {
	if t.Kind() == ty.Adt {
		return t.AdtDef()
	}
	return nil
}

// RecordTy implements HirTyLowerer (signatures record nothing).
func (c *ItemCtxt) RecordTy(hir.HirId, *ty.Ty, base.Span) {}

// ExpandFreeAliasTys replaces free (lazy) type aliases in t by their
// definitions, recursively (rustc expand_free_alias_tys).
func ExpandFreeAliasTys(tcx *middle.Ctxt, t *ty.Ty) *ty.Ty {
	if t.Flags()&ty.HasTyFreeAlias == 0 {
		return t
	}
	f := &freeAliasExpander{tcx: tcx}
	return t.FoldWith(f)
}

type freeAliasExpander struct {
	tcx   *middle.Ctxt
	depth int
}

func (f *freeAliasExpander) FoldTy(t *ty.Ty) *ty.Ty {
	if t.Flags()&ty.HasTyFreeAlias == 0 {
		return t
	}
	if t.Kind() == ty.Alias && t.AliasKind() == ty.Free {
		f.depth++
		if f.depth > 128 {
			base.Bugf("collect: recursion limit expanding free alias %v", t)
		}
		a := t.Alias()
		r := ty.Instantiate(f.tcx.TypeOf(a.Def), a.Args).FoldWith(f)
		f.depth--
		return r
	}
	return ty.SuperFoldTy(f, t)
}

func (f *freeAliasExpander) FoldConst(c *ty.Const) *ty.Const { return ty.SuperFoldConst(f, c) }
