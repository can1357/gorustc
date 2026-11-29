package middle

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// CrateSees reports whether an analysis in view sees crate c (design
// §5.1.2): always for the whole-program view and for the view's own crate,
// otherwise when c is in the view crate's [Ctxt.CrateVisibleSet]. Without a
// crate_visible_set provider (unit-test worlds with no name resolution)
// every view sees every crate.
func (tcx *Ctxt) CrateSees(view ty.CrateView, c base.CrateNum) bool {
	vc, ok := view.Crate()
	if !ok || vc == c || !CrateVisibleSetQuery.HasProvider(tcx) {
		return true
	}
	if tcx.g.depsOn {
		tcx.RecordCrateTable(vc, CrateTableDeps)
	}
	return CrateVisibleSetQuery.Get(tcx, vc).Has(c)
}

// ForEachRelevantImplIn is [Ctxt.ForEachRelevantImpl] restricted to the
// impls view sees.
func (tcx *Ctxt) ForEachRelevantImplIn(view ty.CrateView, trait base.DefId, selfTy *ty.Ty, f func(impl base.DefId) bool) {
	if view.IsWholeProgram() {
		tcx.ForEachRelevantImpl(trait, selfTy, f)
		return
	}
	tcx.ForEachRelevantImpl(trait, selfTy, func(impl base.DefId) bool {
		return !tcx.CrateSees(view, impl.Krate) || f(impl)
	})
}

// AllImplsIn is [Ctxt.AllImpls] restricted to the impls view sees.
func (tcx *Ctxt) AllImplsIn(view ty.CrateView, trait base.DefId) []base.DefId {
	return tcx.visibleImpls(view, tcx.AllImpls(trait))
}

// IncoherentImplsIn is [Ctxt.IncoherentImpls] restricted to the impls view
// sees.
func (tcx *Ctxt) IncoherentImplsIn(view ty.CrateView, st ty.SimplifiedType) []base.DefId {
	return tcx.visibleImpls(view, tcx.IncoherentImpls(st))
}

// visibleImpls returns the impls of impls that view sees; impls itself when
// all are visible.
func (tcx *Ctxt) visibleImpls(view ty.CrateView, impls []base.DefId) []base.DefId {
	if view.IsWholeProgram() {
		return impls
	}
	for i, impl := range impls {
		if tcx.CrateSees(view, impl.Krate) {
			continue
		}
		out := append([]base.DefId(nil), impls[:i]...)
		for _, impl := range impls[i+1:] {
			if tcx.CrateSees(view, impl.Krate) {
				out = append(out, impl)
			}
		}
		return out
	}
	return impls
}
