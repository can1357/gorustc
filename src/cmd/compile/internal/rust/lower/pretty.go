package lower

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
)

// tcxPrettyContext serves the HIR pretty-printer from the hir_owner query.
type tcxPrettyContext struct{ tcx *middle.Ctxt }

func (c tcxPrettyContext) Item(id hir.ItemId) *hir.Item { return c.tcx.HirExpectItem(id.OwnerId) }
func (c tcxPrettyContext) TraitItem(id hir.TraitItemId) *hir.TraitItem {
	return c.tcx.HirExpectTraitItem(id.OwnerId)
}
func (c tcxPrettyContext) ImplItem(id hir.ImplItemId) *hir.ImplItem {
	return c.tcx.HirExpectImplItem(id.OwnerId)
}
func (c tcxPrettyContext) ForeignItem(id hir.ForeignItemId) *hir.ForeignItem {
	return c.tcx.HirExpectForeignItem(id.OwnerId)
}
func (c tcxPrettyContext) Body(id hir.BodyId) *hir.Body           { return c.tcx.HirBody(id) }
func (c tcxPrettyContext) Attrs(id hir.HirId) []*syntax.Attribute { return c.tcx.HirAttrs(id) }

// PrettyContext returns the nested-item, body and attribute access the HIR
// pretty-printer needs, backed by the hir_owner query of tcx.
func PrettyContext(tcx *middle.Ctxt) hir.PrettyContext { return tcxPrettyContext{tcx} }

// PrettyPrintCrate renders the HIR of crate krate as `rustc -Zunpretty=hir`
// does, lowering its owners on demand. opts.ParseAttrs defaults to
// [ParsedAttrs].
func PrettyPrintCrate(tcx *middle.Ctxt, krate base.CrateNum, opts hir.PrettyOptions) string {
	if opts.ParseAttrs == nil {
		opts.ParseAttrs = ParsedAttrs(opts.SourceMap)
	}
	root, ok := tcx.HirOwnerNode(middle.CrateRoot(krate)).(*hir.Crate)
	if !ok {
		base.Bugf("crate root of %v is not a crate node", krate)
	}
	return hir.PrettyPrintCrate(PrettyContext(tcx), root, &opts)
}
