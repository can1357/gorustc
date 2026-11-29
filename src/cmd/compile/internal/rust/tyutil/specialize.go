package tyutil

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/traits"
	"cmd/compile/internal/rust/ty"
)

// Specialization (rustc_trait_selection/src/traits/specialize).
//
// rustc builds the graph of a trait per crate by inserting the local impls
// one by one, checking each against its potential siblings for overlap and
// descending into the impl it specializes. gorustc sees the impls of all
// crates at once and, as programs are valid, needs no overlap errors: the
// parent of an impl is the most specific impl it specializes. That set is
// computed lazily per impl (impl_parent) and stays tiny:
//
//   - an impl can only specialize if its crate enables `specialization` or
//     `min_specialization` (rustc additionally accepts spans from macros
//     with `#[allow_internal_unstable(specialization)]`, which no library
//     macro has); impls of other crates are always roots;
//   - the candidates are the impls the trait-ref-level fast reject lets
//     through among the blanket impls and the impls with the same
//     simplified self type (a blanket impl can only specialize blanket
//     impls);
//   - overlapping impls of `#[marker]` traits never form parent edges.

func init() {
	providers = append(providers, func() {
		middle.ImplParentQuery.Provide(implParent)
		middle.SpecializationGraphOfQuery.Provide(specializationGraphOf)
		middle.SpecializesQuery.Provide(specializes)
	})
}

// specializationEnabledIn reports whether crate c enables specialization
// (rustc specialization_enabled_in).
func specializationEnabledIn(tcx *middle.Ctxt, c base.CrateNum) bool {
	f := tcx.CrateFeatures(c)
	return f.Enabled("specialization") || f.Enabled("min_specialization")
}

// specializes reports whether impl [0] specializes impl [1]: for every
// type impl [0] applies to, impl [1] applies too (rustc specializes).
func specializes(tcx *middle.Ctxt, key [2]base.DefId) bool {
	impl1, impl2 := key[0], key[1]
	if !specializationEnabledIn(tcx, impl1.Krate) {
		return false
	}
	h1 := tcx.ImplTraitHeader(impl1)
	if h1 == nil {
		base.Bugf("tyutil: specializes of inherent impl %v", impl1)
	}
	// A negative impl cannot specialize a positive one or vice versa.
	if h1.Polarity != tcx.ImplPolarity(impl2) {
		return false
	}
	return traits.SpecializesRaw(tcx, impl1, impl2)
}

// implParent computes the impl that impl specializes, base.NoDef for
// roots (rustc impl_parent / Graph::parent).
func implParent(tcx *middle.Ctxt, impl base.DefId) base.DefId {
	if !specializationEnabledIn(tcx, impl.Krate) {
		return base.NoDef
	}
	tr, ok := tcx.ImplTraitRef(impl)
	if !ok {
		base.Bugf("tyutil: impl_parent of inherent impl %v", impl)
	}
	if tr.Flags()&ty.HasError != 0 || tcx.TraitDef(tr.Def).IsMarker {
		return base.NoDef
	}
	ti := tcx.TraitImplsOf(tr.Def)
	best := base.NoDef
	consider := func(c base.DefId) {
		if c == impl {
			return
		}
		ctr, _ := tcx.ImplTraitRef(c)
		// impl's parameters are placeholders, c's are instantiated.
		if !ty.RelateRigidInfer.ArgsMayUnify(tr.Args, ctr.Args) {
			return
		}
		if !tcx.Specializes(impl, c) {
			return
		}
		// The impls impl specializes form a chain: keep the most specific.
		if !best.IsValid() || tcx.Specializes(c, best) {
			best = c
		}
	}
	for _, c := range ti.BlanketImpls {
		consider(c)
	}
	if st, ok := ty.SimplifyTypeEnv(tcx, tr.SelfTy(), ty.TreatParamsInstantiateWithInfer); ok {
		for _, c := range ti.ImplsFor(st) {
			consider(c)
		}
	}
	return best
}

// specializationGraphOf builds the whole graph of trait from impl_parent
// (rustc specialization_graph_provider).
func specializationGraphOf(tcx *middle.Ctxt, trait base.DefId) *middle.SpecializationGraph {
	impls := tcx.AllImpls(trait)
	parent := make(map[base.DefId]base.DefId, len(impls))
	children := map[base.DefId]*ty.TraitImpls{}
	for _, impl := range impls {
		p, ok := tcx.ImplParent(impl)
		if !ok {
			p = trait
		}
		parent[impl] = p
		ch := children[p]
		if ch == nil {
			ch = &ty.TraitImpls{}
			children[p] = ch
		}
		tr, _ := tcx.ImplTraitRef(impl)
		st, ok := ty.SimplifyTypeEnv(tcx, tr.SelfTy(), ty.TreatParamsInstantiateWithInfer)
		ch.Add(impl, st, ok)
	}
	return middle.NewSpecializationGraph(trait, parent, children)
}
