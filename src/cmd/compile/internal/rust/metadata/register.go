package metadata

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
)

// Register installs, for the compilation of tcx, the extern providers that
// serve every per-crate query of a crate loaded from metadata ([Load]).
// Each is chained in front of the extern provider registered before it
// (the in-memory one of crates expanded in this process), so it must be
// called after the eager phase registered its providers. Queries computed
// from these (codegen attributes, stability, trait_impls_of, lang items,
// visible parents, ...) need no metadata provider.
func Register(tcx *middle.Ctxt) {
	defQuery(tcx, middle.DefPathHashQuery, func(cr *Crate, d base.DefId) uint64 { return cr.DefPathHash(d.Index) })
	defQuery(tcx, middle.VisibilityQuery, (*Crate).Visibility)
	defQuery(tcx, middle.AttrsQuery, (*Crate).Attrs)
	defQuery(tcx, middle.HirOwnerQuery, (*Crate).Owner)
	defQuery(tcx, middle.HirModuleItemsQuery, (*Crate).ModuleItems)
	defQuery(tcx, middle.DefHasTypeOrConstParamsQuery, (*Crate).HasTypeOrConstParams)
	defQuery(tcx, middle.AssocItemHeaderQuery, (*Crate).AssocItemHeader)
	defQuery(tcx, middle.ExpnThatDefinedQuery, (*Crate).ExpnThatDefined)

	tcxDefQuery(tcx, middle.OwnerSigFingerprintQuery, func(tcx *middle.Ctxt, cr *Crate, d base.DefId) middle.Fingerprint {
		return cr.ownerFP(tcx, d, ownerOffSig)
	})
	tcxDefQuery(tcx, middle.OwnerBodyFingerprintQuery, func(tcx *middle.Ctxt, cr *Crate, d base.DefId) middle.Fingerprint {
		return cr.ownerFP(tcx, d, ownerOffBody)
	})
	tcxDefQuery(tcx, middle.OwnerPosFingerprintQuery, func(tcx *middle.Ctxt, cr *Crate, d base.DefId) middle.Fingerprint {
		return cr.ownerFP(tcx, d, ownerOffPos)
	})
	registerTableFingerprints(tcx)

	crateQuery(tcx, middle.HirCrateItemsQuery, (*Crate).CrateItems)
	crateQuery(tcx, middle.CrateFeaturesQuery, (*Crate).Features)
	crateQuery(tcx, middle.CrateLangItemDefsQuery, (*Crate).LangItems)
	crateQuery(tcx, middle.CrateDiagnosticItemDefsQuery, (*Crate).DiagnosticItems)
	crateQuery(tcx, middle.CrateCodegenAttrItemsQuery, (*Crate).CodegenAttrItems)
	crateQuery(tcx, middle.CrateLinkForeignModsQuery, (*Crate).LinkForeignMods)
	crateQuery(tcx, middle.ImplHeadersQuery, (*Crate).ImplHeaders)
	crateQuery(tcx, middle.TraitImplsByTraitInCrateQuery, (*Crate).TraitImplsByTrait)
	crateQuery(tcx, middle.CrateTraitImplsQuery, (*Crate).CrateTraitImpls)
	crateQuery(tcx, middle.CrateInherentImplsQuery, (*Crate).InherentImpls)
	crateQuery(tcx, middle.CrateMayHaveIncoherentImplsQuery, (*Crate).MayHaveIncoherentImpls)
	crateQuery(tcx, middle.CrateCodegenRootsQuery, (*Crate).CodegenRoots)
	crateQuery(tcx, middle.CrateNativeLibsQuery, func(cr *Crate) []session.NativeLib { return cr.NativeLibs() })
	crateQuery(tcx, middle.CrateVisibleSetQuery, func(cr *Crate) *middle.CrateSet { return cr.visibleSet() })
	crateQuery(tcx, middle.MainDefQuery, func(*Crate) hir.Res { return hir.Res{} })
	for _, s := range opaqueSections() {
		if s.register != nil {
			s.register(tcx)
		}
	}
}

func defQuery[V any](tcx *middle.Ctxt, q *middle.Query[base.DefId, V], f func(*Crate, base.DefId) V) {
	prev := q.ExternProviderFor(tcx)
	q.ProvideExternFor(tcx, func(tcx *middle.Ctxt, d base.DefId) V {
		if cr, ok := tcx.CrateStore(d.Krate).(*Crate); ok {
			return f(cr, d)
		}
		if prev == nil {
			base.Bugf("metadata: %s of %v: crate is neither loaded from metadata nor in memory", q.Name(), d)
		}
		return prev(tcx, d)
	})
}

func tcxDefQuery[V any](tcx *middle.Ctxt, q *middle.Query[base.DefId, V], f func(*middle.Ctxt, *Crate, base.DefId) V) {
	prev := q.ExternProviderFor(tcx)
	q.ProvideExternFor(tcx, func(tcx *middle.Ctxt, d base.DefId) V {
		if cr, ok := tcx.CrateStore(d.Krate).(*Crate); ok {
			return f(tcx, cr, d)
		}
		if prev == nil {
			base.Bugf("metadata: %s of %v: crate is neither loaded from metadata nor in memory", q.Name(), d)
		}
		return prev(tcx, d)
	})
}

// registerTableFingerprints serves crate_table_fingerprint and
// impl_set_fingerprint for upstream crates: the definition table's from
// the header (it is span-free and stored at encode time), every other
// table through the local (collect) provider over the tables metadata
// serves, which therefore yields the values computed from source.
func registerTableFingerprints(tcx *middle.Ctxt) {
	tq := middle.CrateTableFingerprintQuery
	tprev := tq.ExternProviderFor(tcx)
	tq.ProvideExternFor(tcx, func(tcx *middle.Ctxt, k middle.CrateTableKey) middle.Fingerprint {
		if cr, ok := tcx.CrateStore(k.Crate).(*Crate); ok && k.Table == middle.CrateTableDefs {
			return cr.Header().DefTableFingerprint
		}
		if tprev == nil {
			base.Bugf("metadata: no provider of crate_table_fingerprint")
		}
		return tprev(tcx, k)
	})
	iq := middle.ImplSetFingerprintQuery
	if iprev := iq.ExternProviderFor(tcx); iprev != nil {
		iq.ProvideExternFor(tcx, iprev)
	}
}

func crateQuery[V any](tcx *middle.Ctxt, q *middle.Query[base.CrateNum, V], f func(*Crate) V) {
	prev := q.ExternProviderFor(tcx)
	q.ProvideExternFor(tcx, func(tcx *middle.Ctxt, c base.CrateNum) V {
		if cr, ok := tcx.CrateStore(c).(*Crate); ok {
			return f(cr)
		}
		if prev == nil {
			base.Bugf("metadata: %s of crate %d: crate is neither loaded from metadata nor in memory", q.Name(), c)
		}
		return prev(tcx, c)
	})
}

// visibleSet is crate_visible_set: the crate and every crate of its
// dependency table (the table lists the whole loaded closure).
func (cr *Crate) visibleSet() *middle.CrateSet {
	cr.resolveDeps()
	set := middle.NewCrateSet(len(cr.sess.Graph.Crates))
	set.Add(cr.num)
	for _, d := range cr.deps {
		set.Add(d)
	}
	return set
}
