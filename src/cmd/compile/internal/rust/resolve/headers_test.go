package resolve

import (
	"slices"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/collect"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

type hirOpaqueFinder struct {
	hir.VisitorBase
	out []base.DefId
}

func (v *hirOpaqueFinder) VisitOpaqueTy(o *hir.OpaqueTy) {
	v.out = append(v.out, o.DefId)
	hir.WalkOpaqueTy(v, o)
}

// TestHeadersSysroot checks impl_headers and assoc_item_header of core,
// alloc and std against the lowered and collected impls and items.
func TestHeadersSysroot(t *testing.T) {
	if testing.Short() || !sysrootAvailable() {
		t.Skip("slow")
	}
	collect.Provide()
	tcx, _ := runEagerSource(t, "fn main() {}\n", "2021")
	p := ProgramOf(tcx)
	impls, simplified, items := 0, 0, 0
	seenTraits := map[base.DefId]bool{}
	for _, c := range tcx.Crates() {
		switch tcx.CrateName(c) {
		case "core", "alloc", "std":
		default:
			continue
		}
		for _, h := range tcx.ImplHeaders(c) {
			impls++
			name := tcx.DefPathDebugStr(h.Impl)
			tr, ok := tcx.ImplTraitRef(h.Impl)
			if ok != (h.Trait != base.NoDef) || ok && tr.Def != h.Trait {
				t.Errorf("%s: trait %v, header %v", name, tr.Def, h.Trait)
			}
			want, simp := ty.SimplifyType(tcx.TypeOf(h.Impl), ty.TreatParamsInstantiateWithInfer)
			switch h.SelfTyKind {
			case middle.ImplSelfTySimplified:
				simplified++
				if !simp || want != h.SelfTy {
					t.Errorf("%s: self type simplifies to %+v %v, header %+v", name, want, simp, h.SelfTy)
				}
			case middle.ImplSelfTyBlanket:
				if simp {
					t.Errorf("%s: blanket header, self type simplifies to %+v", name, want)
				}
			}
			checkHasParams(t, tcx, h.Impl)
			for _, item := range tcx.AssociatedItemDefIds(h.Impl) {
				checkAssocHeader(t, tcx, item)
				checkHasParams(t, tcx, item)
				items++
			}
			if h.Trait != base.NoDef && !seenTraits[h.Trait] && p.isLoaded(h.Trait.Krate) {
				seenTraits[h.Trait] = true
				for _, item := range tcx.AssociatedItemDefIds(h.Trait) {
					checkAssocHeader(t, tcx, item)
					items++
				}
			}
		}
	}
	// crate_codegen_attr_items against the attributes of every owner.
	for _, c := range tcx.Crates() {
		if !tcx.CrateLoaded(c) {
			continue
		}
		listed := map[base.DefId]bool{}
		for _, d := range tcx.CrateCodegenAttrItems(c) {
			listed[d] = true
		}
		items := tcx.HirCrateItems(c)
		for _, list := range [][]base.DefId{items.FreeItems, items.ImplItems} {
			for _, d := range list {
				want := false
				switch tcx.DefKind(d) {
				case base.DefGlobalAsm:
					want = true
				case base.DefFn, base.DefStatic, base.DefAssocFn:
					for _, a := range tcx.Attrs(d) {
						for _, n := range codegenAttrNames {
							want = want || a.HasName(n)
						}
						if a.HasName("lang") && weakLangItem(a) {
							want = true
						}
					}
				}
				if want != listed[d] {
					t.Errorf("%s: codegen attr item %v, listed %v", tcx.DefPathDebugStr(d), want, listed[d])
				}
			}
		}
	}
	// crate_link_foreign_mods against hir_crate_items.
	for _, c := range tcx.Crates() {
		if !tcx.CrateLoaded(c) {
			continue
		}
		var want []base.DefId
		for _, d := range tcx.HirCrateItems(c).FreeItems {
			if tcx.DefKind(d) != base.DefForeignMod {
				continue
			}
			for _, a := range tcx.Attrs(d) {
				if a.HasName("link") {
					want = append(want, d)
					break
				}
			}
		}
		got := tcx.CrateLinkForeignMods(c)
		if len(got) != len(want) {
			t.Errorf("%s: %d link foreign mods, want %d", tcx.CrateName(c), len(got), len(want))
			continue
		}
		slices.SortFunc(want, func(a, b base.DefId) int { return int(a.Index) - int(b.Index) })
		for i := range want {
			if got[i].Def != want[i] {
				t.Errorf("%s: link foreign mod %d is %v, want %v", tcx.CrateName(c), i, got[i].Def, want[i])
			}
		}
	}
	t.Logf("%d impls (%d simplified from the header), %d trait/impl items", impls, simplified, items)
}

func checkAssocHeader(t *testing.T, tcx *middle.Ctxt, def base.DefId) {
	t.Helper()
	h := tcx.AssocItemHeader(def)
	name := tcx.DefPathDebugStr(def)
	var wantName string
	var wantDef hir.Defaultness
	switch n := tcx.HirNodeByDefId(def).(type) {
	case *hir.TraitItem:
		wantName, wantDef = n.Ident.Name, n.Defaultness
	case *hir.ImplItem:
		wantName, wantDef = n.Ident.Name, hir.DefaultnessFinal
		if n.ImplKind.Trait {
			wantDef = n.ImplKind.Defaultness
			if h.TraitItem != n.ImplKind.TraitItemDefId {
				t.Errorf("%s: trait item %v, HIR %v", name, h.TraitItem, n.ImplKind.TraitItemDefId)
			}
		} else if h.TraitItem != base.NoDef {
			t.Errorf("%s: inherent impl item with trait item %v", name, h.TraitItem)
		}
	default:
		return
	}
	if h.Name != wantName || h.Defaultness != wantDef {
		t.Errorf("%s: header %q %v, HIR %q %v", name, h.Name, h.Defaultness, wantName, wantDef)
	}
	if h.Kind != ty.AssocFn {
		return
	}
	v := &hirOpaqueFinder{}
	v.Self = v
	if out, ok := tcx.HirGetFnOutput(def); ok {
		v.VisitFnRetTy(out)
	}
	if len(v.out) != len(h.RpitOpaques) {
		t.Errorf("%s: opaques %v, HIR %v", name, h.RpitOpaques, v.out)
		return
	}
	for i := range v.out {
		if v.out[i] != h.RpitOpaques[i] {
			t.Errorf("%s: opaques %v, HIR %v", name, h.RpitOpaques, v.out)
			return
		}
	}
}

func checkHasParams(t *testing.T, tcx *middle.Ctxt, def base.DefId) {
	t.Helper()
	if got, want := tcx.DefHasTypeOrConstParams(def), tcx.GenericsOf(def).RequiresMonomorphization(); got != want {
		t.Errorf("%s: has params %v, generics_of says %v", tcx.DefPathDebugStr(def), got, want)
	}
}

func weakLangItem(a *syntax.Attribute) bool {
	v, ok := a.ValueStr()
	return ok && weakLangItems[v]
}
