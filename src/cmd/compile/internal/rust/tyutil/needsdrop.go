package tyutil

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// Drop glue analysis (rustc_ty_utils/src/needs_drop.rs) and destructor
// lookup (rustc calculate_dtor / calculate_async_dtor).

func init() {
	providers = append(providers, func() {
		middle.NeedsDropRawQuery.Provide(needsDropRaw)
		middle.NeedsAsyncDropRawQuery.Provide(needsAsyncDropRaw)
		middle.HasSignificantDropRawQuery.Provide(hasSignificantDropRaw)
		middle.AdtDropTysQuery.Provide(adtDropTys)
		middle.AdtAsyncDropTysQuery.Provide(adtAsyncDropTys)
		middle.AdtSignificantDropTysQuery.Provide(adtSignificantDropTys)
		middle.AdtDestructorQuery.Provide(adtDestructor)
		middle.AdtAsyncDestructorQuery.Provide(adtAsyncDestructor)
	})
}

// dtorType classifies the destructor of an ADT (rustc DtorType).
type dtorType uint8

const (
	noDtor dtorType = iota
	// insignificantDtor: `#[rustc_insignificant_dtor]`.
	insignificantDtor
	significantDtor
)

type adtDtorFn func(tcx *middle.Ctxt, a *ty.AdtDef) dtorType

func adtHasDtor(tcx *middle.Ctxt, a *ty.AdtDef) dtorType {
	if tcx.AdtDestructor(a.Did) != nil {
		return significantDtor
	}
	return noDtor
}

func adtHasAsyncDtor(tcx *middle.Ctxt, a *ty.AdtDef) dtorType {
	if tcx.AdtAsyncDestructor(a.Did) != nil {
		return significantDtor
	}
	return noDtor
}

// adtConsiderInsignificantDtor treats `#[rustc_insignificant_dtor]` ADTs
// (std wrappers like HashMap) as having an insignificant destructor.
func adtConsiderInsignificantDtor(tcx *middle.Ctxt, a *ty.AdtDef) dtorType {
	switch {
	case tcx.HasAttr(a.Did, "rustc_insignificant_dtor"):
		return insignificantDtor
	case tcx.AdtDestructor(a.Did) != nil:
		return significantDtor
	}
	return noDtor
}

type dropTysOptions struct {
	onlySignificant          bool
	asyncDropRecursesIntoBox bool
}

// needsDropTypes iterates over the types whose drop glue the query type's
// drop glue depends on (rustc NeedsDropTypes in non-exhaustive mode): it
// yields types the caller may be able to normalize further (parameters,
// aliases, arrays of unknown length), or always=true as soon as some
// component always needs drop.
type needsDropTypes struct {
	tcx       *middle.Ctxt
	env       ty.TypingEnv
	seen      map[*ty.Ty]struct{}
	unchecked []pendingTy
	adtDtor   adtDtorFn
	opts      dropTysOptions
	// comps is a reused buffer for the drop components of one type.
	comps []*ty.Ty
}

type pendingTy struct {
	t     *ty.Ty
	level int
}

func newNeedsDropTypes(tcx *middle.Ctxt, env ty.TypingEnv, t *ty.Ty, adtDtor adtDtorFn, opts dropTysOptions) *needsDropTypes {
	return &needsDropTypes{
		tcx:       tcx,
		env:       env,
		seen:      map[*ty.Ty]struct{}{t: {}},
		unchecked: []pendingTy{{t, 0}},
		adtDtor:   adtDtor,
		opts:      opts,
	}
}

func (it *needsDropTypes) queue(t *ty.Ty, level int) {
	if _, ok := it.seen[t]; ok {
		return
	}
	it.seen[t] = struct{}{}
	it.unchecked = append(it.unchecked, pendingTy{t, level})
}

// next returns the next type needing a decision by the caller, always=true
// if drop is always needed, or ok=false when exhausted.
func (it *needsDropTypes) next() (t *ty.Ty, always, ok bool) {
	tcx := it.tcx
	for len(it.unchecked) > 0 {
		p := it.unchecked[len(it.unchecked)-1]
		it.unchecked = it.unchecked[:len(it.unchecked)-1]
		if p.level > recursionLimit {
			base.Bugf("tyutil: overflow while checking whether %v requires drop", p.t)
		}
		comps, ok := middle.AppendNeedsDropComponents(it.comps[:0], p.t, false)
		it.comps = comps[:0]
		if !ok {
			return p.t, true, true
		}
		for _, c := range comps {
			switch c.Kind() {
			case ty.Coroutine:
				// Whether a coroutine needs drop is computed on its MIR,
				// which is built with this query: always drop.
				return p.t, true, true
			case ty.CoroutineWitness:
				base.Bugf("tyutil: coroutine witness %v in drop components", c)
			}
			if tcx.IsCopyModuloRegions(it.env, c) {
				continue
			}
			switch c.Kind() {
			case ty.Closure:
				for _, u := range c.ClosureArgs().UpvarTys() {
					it.queue(u, p.level+1)
				}
			case ty.CoroutineClosure:
				for _, u := range c.CoroutineClosureArgs().UpvarTys() {
					it.queue(u, p.level+1)
				}
			case ty.Adt:
				tys, alw := it.adtComponents(c.AdtDef(), c.Args())
				if alw {
					return p.t, true, true
				}
				for _, r := range tys {
					if n, ok := tcx.TryNormalizeErasingRegions(it.env, r); ok {
						r = n
					}
					it.queue(r, p.level+1)
				}
			case ty.Alias, ty.Array, ty.Param:
				if c == p.t {
					// The caller may normalize further than we can.
					return c, false, true
				}
				it.queue(c, p.level+1)
			case ty.Foreign, ty.Dynamic:
				return p.t, true, true
			default:
				base.Bugf("tyutil: unexpected type returned by needs_drop_components: %v", c)
			}
		}
	}
	return nil, false, false
}

// adtComponents returns the types an ADT's drop depends on (the closure
// of rustc drop_tys_helper).
func (it *needsDropTypes) adtComponents(a *ty.AdtDef, args ty.GenericArgs) (tys []*ty.Ty, always bool) {
	tcx := it.tcx
	switch {
	case a.IsManuallyDrop():
		return nil, false
	case it.opts.asyncDropRecursesIntoBox && a.IsBox():
		if args.Len() != 2 {
			base.Bugf("tyutil: Box has unexpected generic args %v", args)
		}
		boxed, alloc := args.TypeAt(0), args.TypeAt(1)
		if boxed.Kind() == ty.Dynamic || boxed.Kind() == ty.Error {
			return []*ty.Ty{alloc}, false
		}
		return []*ty.Ty{boxed, alloc}, false
	}
	switch it.adtDtor(tcx, a) {
	case significantDtor:
		return nil, true
	case insignificantDtor:
		// The arguments must be insignificant too: Vec<T>'s destructor
		// is insignificant for T=i32 but not for T=Mutex.
		return args.Types(), false
	}
	if a.IsUnion() {
		return nil, false
	}
	for _, f := range a.AllFields() {
		ft := tcx.TypeOfInstantiated(f.Did, args)
		if it.opts.onlySignificant || ft.Kind() != ty.Adt {
			// Significance cannot go through the query cache: it could
			// introduce cycles.
			tys = append(tys, ft)
			continue
		}
		// With all drops significant, an ADT needs drop exactly if it has
		// Drop or a transitive field does, which adt_drop_tys caches.
		sub, alw := tcx.AdtDropTys(ft.DefId())
		if alw {
			return nil, true
		}
		for _, s := range sub {
			tys = append(tys, ty.Instantiate(s, ft.Args()))
		}
	}
	return tys, false
}

// anyNeedsDrop reports whether the iterator yields something that needs
// drop; arrays of known length are decided by their element (rustc
// filter_array_elements).
func anyNeedsDrop(it *needsDropTypes, elemQuery *middle.Query[middle.TyInput, bool]) bool {
	for {
		t, always, ok := it.next()
		if !ok {
			return false
		}
		if always {
			return true
		}
		if t.Kind() == ty.Array {
			if elemQuery.Get(it.tcx, middle.TyInput{Env: it.env, Ty: t.Elem()}) {
				return true
			}
			continue
		}
		return true
	}
}

func needsDropRaw(tcx *middle.Ctxt, key middle.TyInput) bool {
	return anyNeedsDrop(newNeedsDropTypes(tcx, key.Env, key.Ty, adtHasDtor, dropTysOptions{}), middle.NeedsDropRawQuery)
}

func needsAsyncDropRaw(tcx *middle.Ctxt, key middle.TyInput) bool {
	it := newNeedsDropTypes(tcx, key.Env, key.Ty, adtHasAsyncDtor, dropTysOptions{asyncDropRecursesIntoBox: true})
	return anyNeedsDrop(it, middle.NeedsAsyncDropRawQuery)
}

func hasSignificantDropRaw(tcx *middle.Ctxt, key middle.TyInput) bool {
	it := newNeedsDropTypes(tcx, key.Env, key.Ty, adtConsiderInsignificantDtor, dropTysOptions{onlySignificant: true})
	return anyNeedsDrop(it, middle.NeedsDropRawQuery)
}

// collectDropTys runs the iterator over an ADT's identity type (rustc
// adt_drop_tys and variants).
func collectDropTys(tcx *middle.Ctxt, def base.DefId, adtDtor adtDtorFn, opts dropTysOptions) middle.AdtDropTys {
	it := newNeedsDropTypes(tcx, tcx.TypingEnvNonBodyAnalysis(def), tcx.TypeOf(def), adtDtor, opts)
	var out []*ty.Ty
	for {
		t, always, ok := it.next()
		if !ok {
			return middle.AdtDropTys{Tys: out}
		}
		if always {
			return middle.AdtDropTys{AlwaysRequiresDrop: true}
		}
		out = append(out, t)
	}
}

func adtDropTys(tcx *middle.Ctxt, def base.DefId) middle.AdtDropTys {
	return collectDropTys(tcx, def, adtHasDtor, dropTysOptions{})
}

func adtAsyncDropTys(tcx *middle.Ctxt, def base.DefId) middle.AdtDropTys {
	return collectDropTys(tcx, def, adtHasAsyncDtor, dropTysOptions{asyncDropRecursesIntoBox: true})
}

func adtSignificantDropTys(tcx *middle.Ctxt, def base.DefId) middle.AdtDropTys {
	return collectDropTys(tcx, def, adtConsiderInsignificantDtor, dropTysOptions{onlySignificant: true})
}

// dropImplsOf returns the impls of trait whose self type is ADT def:
// Drop/AsyncDrop impls are written for the ADT itself, never blanket.
func dropImplsOf(tcx *middle.Ctxt, trait, def base.DefId) []base.DefId {
	var out []base.DefId
	for _, impl := range tcx.TraitImplsOf(trait).ImplsFor(ty.SimplifiedType{Kind: ty.SimpAdt, Def: def}) {
		if t := tcx.TypeOf(impl); t.Kind() == ty.Adt && t.DefId() == def {
			out = append(out, impl)
		}
	}
	return out
}

// adtDestructor finds the `drop` method of the Drop impl of ADT def
// (rustc adt_destructor / calculate_dtor).
func adtDestructor(tcx *middle.Ctxt, def base.DefId) *ty.Destructor {
	drop, ok := tcx.LangItem(middle.LangItemDrop)
	if !ok {
		return nil
	}
	impls := dropImplsOf(tcx, drop, def)
	if len(impls) == 0 {
		return nil
	}
	if len(impls) > 1 {
		base.Bugf("tyutil: multiple Drop impls for %s", tcx.DefPathStr(def))
	}
	items := tcx.AssociatedItemDefIds(impls[0])
	if len(items) == 0 || tcx.DefKind(items[0]) != base.DefAssocFn {
		base.Bugf("tyutil: Drop impl without drop function for %s", tcx.DefPathStr(def))
	}
	return &ty.Destructor{Did: items[0]}
}

// adtAsyncDestructor finds the AsyncDrop impl of ADT def (rustc
// adt_async_destructor / calculate_async_dtor).
func adtAsyncDestructor(tcx *middle.Ctxt, def base.DefId) *middle.AsyncDestructor {
	ad, ok := tcx.LangItem(middle.LangItemAsyncDrop)
	if !ok {
		return nil
	}
	impls := dropImplsOf(tcx, ad, def)
	switch len(impls) {
	case 0:
		return nil
	case 1:
		return &middle.AsyncDestructor{ImplDid: impls[0]}
	}
	base.Bugf("tyutil: multiple AsyncDrop impls for %s", tcx.DefPathStr(def))
	return nil
}
