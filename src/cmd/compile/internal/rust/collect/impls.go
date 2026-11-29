package collect

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Impl indexes: the per-crate lists of traits and trait impls, the
// per-trait impl index (rustc_middle/src/ty/trait_def.rs) and the inherent
// impl index (rustc_hir_analysis/src/coherence/inherent_impls.rs). No
// coherence, orphan or overlap checking is done: input is assumed valid.
//
// Whole-program differences from rustc: there is no metadata, so the
// "upstream crates" of rustc are the crates of the graph. trait_impls_of
// visits the crates in topological order (dependencies first; rustc visits
// upstream crates then the local one) and incoherent_impls visits them in
// topological order too (rustc: local crate first, which has no observable
// effect on valid programs).

func init() { providers = append(providers, provideImpls) }

func provideImpls() {
	middle.TraitsInCrateQuery.Provide(traitsProvider)
	middle.TraitImplsInCrateQuery.Provide(traitImplsInCrateProvider)
	middle.ImplHeadersQuery.Provide(implHeadersFallback)
	middle.CrateTraitImplsQuery.Provide(crateTraitImplsProvider)
	middle.TraitImplsOfQuery.Provide(traitImplsOfProvider)
	middle.CrateInherentImplsQuery.Provide(crateInherentImpls)
	middle.CrateMayHaveIncoherentImplsQuery.Provide(crateMayHaveIncoherentImpls)
	middle.InherentImplsQuery.Provide(inherentImpls)
	middle.IncoherentImplsQuery.Provide(incoherentImplsProvider)
}

// traitsProvider lists the traits and trait aliases of crate c in
// definition order (rustc traits_provider).
func traitsProvider(tcx *middle.Ctxt, c base.CrateNum) []base.DefId {
	var traits []base.DefId
	for _, id := range tcx.HirCrateItems(c).FreeItems {
		switch tcx.DefKind(id) {
		case base.DefTrait, base.DefTraitAlias:
			traits = append(traits, id)
		}
	}
	return traits
}

// traitImplsInCrateProvider lists the trait impls of crate c in definition
// order (rustc trait_impls_in_crate_provider). DefData.ImplOfTrait is set
// by the resolver, so no impl header is lowered.
func traitImplsInCrateProvider(tcx *middle.Ctxt, c base.CrateNum) []base.DefId {
	var impls []base.DefId
	for _, id := range tcx.HirCrateItems(c).FreeItems {
		if tcx.IsTraitImpl(id) {
			impls = append(impls, id)
		}
	}
	return impls
}

// traitImplsByTraitInCrate groups the trait impls of crate c by implemented
// trait, each list in definition order (the per-trait tables rustc's
// encode_impls writes into crate metadata and the resolver's local
// trait_impls map). Not registered: resolve provides the query from the
// impl headers' trait paths; this lowering-based version serves the tests.
func traitImplsByTraitInCrate(tcx *middle.Ctxt, c base.CrateNum) map[base.DefId][]base.DefId {
	impls := tcx.TraitImplsInCrate(c)
	m := make(map[base.DefId][]base.DefId)
	for _, impl := range impls {
		tr, ok := tcx.ImplTraitRef(impl)
		if !ok {
			base.Bugf("collect: trait impl %s has no impl_trait_header", tcx.DefPathDebugStr(impl))
		}
		m[tr.Def] = append(m[tr.Def], impl)
	}
	return m
}

// implHeadersFallback lists the impls of crate c in definition order
// (impl_headers without a resolver). Trait impls take their trait from
// impl_trait_header; every self type is left ImplSelfTyUnknown, so the
// consumers lower exactly the self types they need through type_of.
func implHeadersFallback(tcx *middle.Ctxt, c base.CrateNum) []middle.ImplHeader {
	// The trait of each trait impl comes from trait_impls_by_trait_in_crate
	// (resolve answers it from the header trait paths alone) when it has
	// a provider; otherwise from impl_trait_header.
	items := tcx.HirCrateItems(c).FreeItems
	nImpls := 0
	for _, id := range items {
		if tcx.DefKind(id) == base.DefImpl {
			nImpls++
		}
	}
	var traitOf map[base.DefId]base.DefId
	if middle.TraitImplsByTraitInCrateQuery.HasProvider(tcx) {
		traitOf = make(map[base.DefId]base.DefId, nImpls)
		for t, impls := range tcx.TraitImplsByTraitInCrate(c) {
			for _, impl := range impls {
				traitOf[impl] = t
			}
		}
	}
	hs := make([]middle.ImplHeader, 0, nImpls)
	for _, id := range items {
		d := tcx.DefData(id)
		if d.Kind != base.DefImpl {
			continue
		}
		h := middle.ImplHeader{Impl: id, Trait: base.NoDef}
		if d.ImplOfTrait {
			if t, ok := traitOf[id]; ok {
				h.Trait = t
			} else {
				tr, ok := tcx.ImplTraitRef(id)
				if !ok {
					base.Bugf("collect: trait impl %s has no impl_trait_header", tcx.DefPathDebugStr(id))
				}
				h.Trait = tr.Def
			}
		}
		hs = append(hs, h)
	}
	return hs
}

// crateTraitImplsProvider groups the trait impl headers of crate c by
// implemented trait, each list in definition order (the per-trait tables
// rustc's encode_impls writes into crate metadata). This is an encodable
// table: every header has a known self type (ImplSelfTySimplified or
// ImplSelfTyBlanket); the self types impl_headers does not tell are
// simplified here from type_of.
func crateTraitImplsProvider(tcx *middle.Ctxt, c base.CrateNum) map[base.DefId][]middle.ImplHeader {
	hs := tcx.ImplHeaders(c)
	// Size each trait's list first so that all lists share one exactly
	// sized backing array.
	counts := make(map[base.DefId]int)
	n := 0
	for i := range hs {
		if hs[i].Trait != base.NoDef {
			counts[hs[i].Trait]++
			n++
		}
	}
	backing := make([]middle.ImplHeader, 0, n)
	m := make(map[base.DefId][]middle.ImplHeader, len(counts))
	for _, h := range hs {
		if h.Trait == base.NoDef {
			continue
		}
		if h.SelfTyKind == middle.ImplSelfTyUnknown {
			st, ok := ty.SimplifyTypeEnv(tcx, tcx.TypeOf(h.Impl), ty.TreatParamsInstantiateWithInfer)
			if ok {
				h.SelfTyKind, h.SelfTy = middle.ImplSelfTySimplified, st
			} else {
				h.SelfTyKind = middle.ImplSelfTyBlanket
			}
		}
		l, ok := m[h.Trait]
		if !ok {
			k := counts[h.Trait]
			l = backing[len(backing) : len(backing) : len(backing)+k]
			backing = backing[:len(backing)+k]
		}
		m[h.Trait] = append(l, h)
	}
	return m
}

// traitImplsOfProvider builds the impl index of trait (rustc
// trait_impls_of_provider): every impl of the trait over every crate that
// can name it (the trait's crate and its transitive dependents), in
// topological crate order and definition order within a crate, bucketed by
// the simplified self type, or blanket when the self type does not
// simplify. It reads only the crate_trait_impls tables, so a metadata
// decoder serving them keeps upstream crates unlowered.
func traitImplsOfProvider(tcx *middle.Ctxt, trait base.DefId) *ty.TraitImpls {
	impls := new(ty.TraitImpls)
	for _, c := range cratesSeeing(tcx, trait.Krate) {
		for _, h := range tcx.CrateTraitImpls(c)[trait] {
			switch h.SelfTyKind {
			case middle.ImplSelfTySimplified:
				impls.Add(h.Impl, h.SelfTy, true)
			case middle.ImplSelfTyBlanket:
				impls.Add(h.Impl, ty.SimplifiedType{}, false)
			default:
				base.Bugf("collect: crate_trait_impls(%d) has impl %s with an unknown self type", c, tcx.DefPathDebugStr(h.Impl))
			}
		}
	}
	return impls
}

// cratesSeeing returns, in topological order, the crates that can name
// crate k's items: those whose view sees k (design §5.1.2; k itself
// included). trait_impls_of stays a whole-program index over them;
// consumers filter by their own view.
func cratesSeeing(tcx *middle.Ctxt, k base.CrateNum) []base.CrateNum {
	var out []base.CrateNum
	for _, c := range tcx.Crates() {
		if tcx.CrateSees(ty.ViewOfCrate(c), k) {
			out = append(out, c)
		}
	}
	return out
}

// inherentImpls returns the inherent impls of an ADT, foreign type or trait
// (as `dyn Trait` principal) def (rustc inherent_impls). Coherent inherent
// impls always live in the crate defining the type.
func inherentImpls(tcx *middle.Ctxt, def base.DefId) []base.DefId {
	return tcx.CrateInherentImpls(def.Krate).InherentImpls[def]
}

// incoherentImplsProvider returns the incoherent inherent impls for st over
// all crates (rustc incoherent_impls_provider), from the
// crate_inherent_impls tables of the crates that have incoherent impls.
func incoherentImplsProvider(tcx *middle.Ctxt, st ty.SimplifiedType) []base.DefId {
	if def, ok := st.DefId(); ok && !tcx.HasAttr(def, "rustc_has_incoherent_inherent_impls") {
		return nil
	}
	var impls []base.DefId
	for _, c := range tcx.Crates() {
		if tcx.CrateMayHaveIncoherentImpls(c) {
			impls = append(impls, tcx.CrateInherentImpls(c).IncoherentImpls[st]...)
		}
	}
	return impls
}

// crateMayHaveIncoherentImpls reports whether crate c has incoherent
// inherent impls. It reads only the crate_inherent_impls table (served by
// a metadata decoder for upstream crates), so it is exact.
func crateMayHaveIncoherentImpls(tcx *middle.Ctxt, c base.CrateNum) bool {
	return len(tcx.CrateInherentImpls(c).IncoherentImpls) > 0
}

// crateInherentImpls buckets the inherent impls of crate c by self type
// (rustc crate_inherent_impls with InherentCollect::check_item), from the
// impl headers; only impls whose header does not tell the self type are
// lowered through type_of. This is an encodable table: inherent_impls,
// incoherent_impls and crate_may_have_incoherent_impls read nothing else.
func crateInherentImpls(tcx *middle.Ctxt, c base.CrateNum) *middle.CrateInherentImpls {
	m := &middle.CrateInherentImpls{
		InherentImpls:   map[base.DefId][]base.DefId{},
		IncoherentImpls: map[ty.SimplifiedType][]base.DefId{},
	}
	for _, h := range tcx.ImplHeaders(c) {
		if h.Trait != base.NoDef {
			continue
		}
		var st ty.SimplifiedType
		switch h.SelfTyKind {
		case middle.ImplSelfTySimplified:
			st = h.SelfTy
		case middle.ImplSelfTyBlanket:
			base.Bugf("collect: inherent impl %s on a type parameter", tcx.DefPathDebugStr(h.Impl))
		default:
			st = inherentSelfTy(tcx, h.Impl)
		}
		switch st.Kind {
		case ty.SimpAdt, ty.SimpForeign, ty.SimpTrait:
			// rustc InherentCollect::check_def_id: in the type's own crate
			// a coherent inherent impl; elsewhere an incoherent impl of a
			// `#[rustc_has_incoherent_inherent_impls]` type.
			if st.Def.Krate == c {
				m.InherentImpls[st.Def] = append(m.InherentImpls[st.Def], h.Impl)
			} else {
				m.IncoherentImpls[st] = append(m.IncoherentImpls[st], h.Impl)
			}
		case ty.SimpBool, ty.SimpChar, ty.SimpInt, ty.SimpUint, ty.SimpFloat, ty.SimpStr, ty.SimpArray,
			ty.SimpSlice, ty.SimpPtr, ty.SimpRef, ty.SimpNever, ty.SimpFunction, ty.SimpTuple:
			// rustc check_primitive_impl.
			m.IncoherentImpls[st] = append(m.IncoherentImpls[st], h.Impl)
		case ty.SimpError:
		case ty.SimpMarkerTraitObject:
			base.Bugf("collect: inherent impl %s on a trait object without principal", tcx.DefPathDebugStr(h.Impl))
		default:
			base.Bugf("collect: unexpected self type %v of inherent impl %s", st, tcx.DefPathDebugStr(h.Impl))
		}
	}
	return m
}

// inherentSelfTy simplifies the self type of inherent impl, read through
// type_of with outer free aliases expanded and pattern types peeled
// (impls on pattern types are allowed exactly when impls on the base type
// are).
func inherentSelfTy(tcx *middle.Ctxt, impl base.DefId) ty.SimplifiedType {
	selfTy := peelOffFreeAliasTys(tcx, tcx.TypeOf(impl))
	for selfTy.Kind() == ty.Pat {
		selfTy = selfTy.Elem()
	}
	if selfTy.Kind() == ty.Dynamic {
		p, ok := selfTy.Preds().PrincipalDefId()
		if !ok {
			base.Bugf("collect: inherent impl %s on a trait object without principal", tcx.DefPathDebugStr(impl))
		}
		return ty.SimplifiedType{Kind: ty.SimpTrait, Def: p}
	}
	st, ok := ty.SimplifyType(selfTy, ty.TreatParamsInstantiateWithInfer)
	if !ok {
		base.Bugf("collect: unexpected self type %v of inherent impl %s", selfTy, tcx.DefPathDebugStr(impl))
	}
	return st
}

// peelOffFreeAliasTys expands outer lazy (free) type aliases (rustc
// TyCtxt::peel_off_free_alias_tys); free aliases are acyclic in valid
// programs.
func peelOffFreeAliasTys(tcx *middle.Ctxt, t *ty.Ty) *ty.Ty {
	for t.Kind() == ty.Alias && t.AliasKind() == ty.Free {
		a := t.Alias()
		t = ty.Instantiate(tcx.TypeOf(a.Def), a.Args)
	}
	return t
}
