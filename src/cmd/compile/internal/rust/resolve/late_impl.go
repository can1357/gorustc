package resolve

import (
	"runtime"
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/lower"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
)

// The impl index: which impls of a crate implement which trait, computed
// from the trait paths of the impl headers alone (no lowering, no type
// information), so that trait_impls_of(T) only lowers T's impls.

func init() {
	extraProviders = append(extraProviders, registerLateProviders)
}

// registerLateProviders registers, for one compilation, the providers of
// trait_impls_by_trait_in_crate and hir_owner (lowering fed by late
// resolution).
func registerLateProviders(tcx *middle.Ctxt, p *Program) {
	traitImpls := func(r *Resolver) map[base.DefId][]base.DefId {
		if r == nil || r.AST == nil {
			return nil
		}
		return r.traitImplIndex(tcx)
	}
	middle.TraitImplsByTraitInCrateQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, c base.CrateNum) map[base.DefId][]base.DefId {
		return traitImpls(p.LoadedResolver(c))
	})
	middle.TraitImplsByTraitInCrateQuery.ProvideExternFor(tcx, func(tcx *middle.Ctxt, c base.CrateNum) map[base.DefId][]base.DefId {
		return traitImpls(FrozenResolver(tcx, c))
	})
	middle.HirOwnerQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, def base.DefId) *hir.OwnerInfo {
		return lower.LowerOwner(tcx, loweringResolver{p.resolverFor(def.Krate)}, def)
	})
	middle.HirOwnerQuery.ProvideExternFor(tcx, func(tcx *middle.Ctxt, def base.DefId) *hir.OwnerInfo {
		return lower.LowerOwner(tcx, loweringResolver{upstreamResolver(tcx, def.Krate)}, def)
	})
}

// ImplTraitDefId returns the trait an impl implements (false for an
// inherent impl), resolving only the trait path of the impl header.
func (r *Resolver) ImplTraitDefId(tcx *middle.Ctxt, impl base.DefId) (base.DefId, bool) {
	if impl.Krate != r.Krate {
		return upstreamResolver(tcx, impl.Krate).ImplTraitDefId(tcx, impl)
	}
	lc := r.lateTables(tcx)
	slot := lc.implTraits.at(impl.Index)
	if x := slot.Load(); x != 0 {
		if x == 1 {
			return base.NoDef, false
		}
		x -= 2
		return base.DefId{Krate: base.CrateNum(x >> 32), Index: base.DefIndex(uint32(x))}, true
	}
	def, ok := r.computeImplTrait(tcx, impl)
	if ok {
		slot.Store(2 + (uint64(def.Krate)<<32 | uint64(def.Index)))
	} else {
		slot.Store(1)
	}
	return def, ok
}

// ImplItemTraitItem returns the trait item the trait impl item def
// implements, as late resolution (and hence the HIR impl item's
// TraitItemDefId) has it: matched hygienically, so items of the same name
// from different macro expansions stay apart. It resolves only the impl's
// trait path (cached), not the item. ok is false if def's impl is not a
// trait impl. Upstream crates: encode side only (see ImplTraitDefId).
func (r *Resolver) ImplItemTraitItem(tcx *middle.Ctxt, def base.DefId) (base.DefId, bool) {
	if def.Krate != r.Krate {
		return upstreamResolver(tcx, def.Krate).ImplItemTraitItem(tcx, def)
	}
	info := r.Owner(def)
	if info == nil || info.Assoc == nil {
		base.Bugf("resolve: %s is not an associated item", tcx.DefPathDebugStr(def))
	}
	trait, ok := r.ImplTraitDefId(tcx, tcx.Parent(def))
	if !ok {
		return base.NoDef, false
	}
	var res hir.Res
	switch k := info.Assoc.Kind.(type) {
	case *syntax.ConstItem:
		res = r.traitItemRes(r.ExpectModule(trait), k.Ident, base.ValueNS, base.DefAssocConst)
	case *syntax.Fn:
		res = r.traitItemRes(r.ExpectModule(trait), k.Ident, base.ValueNS, base.DefAssocFn)
	case *syntax.TyAlias:
		res = r.traitItemRes(r.ExpectModule(trait), k.Ident, base.TypeNS, base.DefAssocTy)
	default:
		base.Unsupportedf(info.Assoc.Span, "impl item kind %T", k)
	}
	return res.DefIdOf(), true
}

func (r *Resolver) computeImplTrait(tcx *middle.Ctxt, impl base.DefId) (base.DefId, bool) {
	info := r.Owner(impl)
	if info == nil || info.Kind != OwnerItem {
		base.Bugf("resolve: %s is not an impl", tcx.DefPathDebugStr(impl))
	}
	k, ok := info.Item.Kind.(*syntax.Impl)
	if !ok {
		base.Bugf("resolve: %s is not an impl", tcx.DefPathDebugStr(impl))
	}
	if k.OfTrait == nil {
		return base.NoDef, false
	}
	o := r.lateTables(tcx).owners.at(impl.Index).Load()
	if o == nil {
		v := newLateVisitor(tcx, r, info, r.ownerEnv(tcx, info))
		v.withGenericParamRib(k.Generics.Params, nil, lrItem, func() {
			v.withSelfRib(base.TypeNS, hir.SelfTyParamRes(middle.CrateRoot(r.Krate)), func() {
				v.resolveImplTraitRef(k)
			})
		})
		o = v.finish()
	}
	pr, _ := o.PartialRes(k.OfTrait.TraitRef.RefID)
	def, ok := pr.Base.R.OptDefId()
	if !ok || pr.UnresolvedSegments != 0 {
		base.Bugf("resolve: unresolved trait of impl %s", tcx.DefPathDebugStr(impl))
	}
	return def, true
}

// ImplSelfTyHeadRes returns the resolution of an impl's self type when
// it is a path type (false otherwise), without resolving the rest of the
// impl: the self type is resolved in the impl's generic parameter and
// `Self` ribs, as rustc's resolve_implementation resolves it, or read from
// the impl's late resolution if that is already computed.
func (r *Resolver) ImplSelfTyHeadRes(tcx *middle.Ctxt, impl base.DefId) (lower.PartialRes, bool) {
	if impl.Krate != r.Krate {
		return upstreamResolver(tcx, impl.Krate).ImplSelfTyHeadRes(tcx, impl)
	}
	info := r.Owner(impl)
	if info == nil || info.Kind != OwnerItem {
		base.Bugf("resolve: %s is not an impl", tcx.DefPathDebugStr(impl))
	}
	k, ok := info.Item.Kind.(*syntax.Impl)
	if !ok {
		base.Bugf("resolve: %s is not an impl", tcx.DefPathDebugStr(impl))
	}
	p, ok := k.SelfTy.Kind.(*syntax.TyPath)
	if !ok {
		return lower.PartialRes{}, false
	}
	if o := r.lateTables(tcx).owners.at(impl.Index).Load(); o != nil {
		return o.PartialRes(k.SelfTy.ID)
	}
	v := newLateVisitor(tcx, r, info, r.ownerEnv(tcx, info))
	var pr lower.PartialRes
	v.withGenericParamRib(k.Generics.Params, nil, lrItem, func() {
		v.withSelfRib(base.TypeNS, hir.SelfTyParamRes(middle.CrateRoot(r.Krate)), func() {
			v.withSelfRib(base.TypeNS, hir.SelfTyAliasRes(impl, k.OfTrait != nil), func() {
				pr = v.smartResolvePath(k.SelfTy.ID, p.QSelf, &p.Path, pathSource{kind: psType})
			})
		})
	})
	v.release()
	return pr, true
}

// traitImplIndex groups the trait impls of the crate by trait, each list
// in definition order. The headers are resolved in parallel.
func (r *Resolver) traitImplIndex(tcx *middle.Ctxt) map[base.DefId][]base.DefId {
	lc := r.lateTables(tcx)
	lc.implIndexOnce.Do(func() {
		impls := tcx.TraitImplsInCrate(r.Krate)
		traits := make([]base.DefId, len(impls))
		parallelFor(tcx, len(impls), func(tcx *middle.Ctxt, i int) {
			t, ok := r.ImplTraitDefId(tcx, impls[i])
			if !ok {
				base.Bugf("resolve: trait impl %s without a trait", tcx.DefPathDebugStr(impls[i]))
			}
			traits[i] = t
		})
		m := make(map[base.DefId][]base.DefId)
		for i, impl := range impls {
			m[traits[i]] = append(m[traits[i]], impl)
		}
		lc.implIndex = m
	})
	return lc.implIndex
}

// parallelFor calls f(i) for i in [0, n) on all cores, each worker with
// its own query handle. A panic (internal error) of a worker is re-raised
// in the caller.
func parallelFor(tcx *middle.Ctxt, n int, f func(tcx *middle.Ctxt, i int)) {
	workers := runtime.GOMAXPROCS(0)
	if workers > n {
		workers = n
	}
	if workers <= 1 {
		for i := range n {
			f(tcx, i)
		}
		return
	}
	var next sync.Mutex
	idx := 0
	var wg sync.WaitGroup
	var panicOnce sync.Once
	var panicVal any
	for range workers {
		wg.Add(1)
		go func(tcx *middle.Ctxt) {
			defer wg.Done()
			defer func() {
				if x := recover(); x != nil {
					panicOnce.Do(func() { panicVal = x })
				}
			}()
			for {
				next.Lock()
				i := idx
				idx += 16
				next.Unlock()
				if i >= n {
					return
				}
				for j := i; j < i+16 && j < n; j++ {
					f(tcx, j)
				}
			}
		}(tcx.Fork())
	}
	wg.Wait()
	if panicVal != nil {
		panic(panicVal)
	}
}
