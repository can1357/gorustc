package collect

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
)

const assocHeaderSrc = `
pub trait Tr {}
pub trait Rp {
    type A;
    const C: u8;
    fn f(&self) -> impl Tr;
    fn h() -> u8 { 0 }
}
pub struct S;
impl Tr for S {}
impl Rp for S {
    type A = u8;
    const C: u8 = 0;
    fn f(&self) -> impl Tr {
        S
    }
}
impl S {
    fn m(self) -> u8 { 0 }
}
`

// TestAssocItemsUseHeaders checks that associated_items, associated_item,
// defaultness and RPITIT creation read assoc_item_header and never lower
// the HIR owners of trait or impl items when it is provided.
func TestAssocItemsUseHeaders(t *testing.T) {
	// Headers computed by the HIR fallback in a twin compilation (same
	// source, same DefIds).
	twin := newRsProg(t, assocHeaderSrc)
	headers := map[base.DefId]middle.AssocItemHeader{}
	for _, it := range twin.all {
		for _, sub := range it.items {
			headers[sub.def] = twin.tcx.AssocItemHeader(sub.def)
		}
	}

	p := newRsProg(t, assocHeaderSrc)
	tcx := p.tcx
	middle.AssocItemHeaderQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) middle.AssocItemHeader {
		h, ok := headers[d]
		if !ok {
			t.Errorf("assoc_item_header of unexpected %s", tcx.DefPathDebugStr(d))
		}
		return h
	})
	var lowered []base.DefId // read only after the queries below finish
	middle.HirOwnerQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *hir.OwnerInfo {
		lowered = append(lowered, d)
		return p.owners[d]
	})

	var containers []base.DefId
	for _, it := range p.all {
		if it.kind == "trait" || it.kind == "impl" {
			containers = append(containers, it.def)
		}
	}
	nItems, nRpitit := 0, 0
	for _, c := range containers {
		if tcx.DefKind(c) == base.DefImpl {
			tcx.Defaultness(c)
		}
		for _, a := range tcx.AssociatedItems(c).InDefinitionOrder() {
			nItems++
			if IsImplTraitInTrait(tcx, a.Def) {
				nRpitit++
			}
			tcx.Defaultness(a.Def)
		}
	}
	if nRpitit != 2 {
		t.Errorf("got %d RPITITs, want 2 (trait and impl side of Rp::f)", nRpitit)
	}
	if nItems != 10 {
		t.Errorf("got %d associated items, want 10", nItems)
	}
	implF := base.NoDef
	for _, it := range p.all {
		if it.kind == "impl" && it.trait != nil {
			for _, sub := range it.items {
				if sub.name == "f" {
					implF = sub.def
				}
			}
		}
	}
	if a := tcx.AssociatedItem(implF); a.TraitItem != headersKey(t, p, "Rp::f") || !a.HasSelf {
		t.Errorf("impl Rp::f: trait item %v has_self %v", a.TraitItem, a.HasSelf)
	}
	for _, d := range lowered {
		switch tcx.DefKind(d) {
		case base.DefAssocFn, base.DefAssocConst, base.DefAssocTy:
			t.Errorf("hir_owner computed for associated item %s", tcx.DefPathDebugStr(d))
		}
	}
}

func headersKey(t *testing.T, p *rsProg, path string) base.DefId {
	d, ok := p.defByPath(path)
	if !ok {
		t.Fatalf("no %s", path)
	}
	return d
}
