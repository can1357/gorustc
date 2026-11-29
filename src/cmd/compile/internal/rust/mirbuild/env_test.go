package mirbuild_test

import (
	"os"
	"slices"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// T abbreviates the common types.
var T = ty.Types

// env is a hand-built compilation for one golden source file: a definition
// table holding the definitions every testdata/src/*.rs file may use (the
// shared prelude, the shared ADTs, a few core items), and fake providers
// for every query MIR building reaches. Bodies are added with the DSL of
// builder_dsl_test.go.
type env struct {
	t    *testing.T
	tcx  *middle.Ctxt
	file *base.SourceFile
	// sp is the span every node gets: it lies inside the golden's source
	// file, so that its edition (2024) is found.
	sp          base.Span
	local, core base.DefId

	generics  map[base.DefId]*ty.Generics
	typeOf    map[base.DefId]*ty.Ty
	fnSigs    map[base.DefId]*ty.FnSig
	adts      map[base.DefId]*ty.AdtDef
	dtors     map[base.DefId]base.DefId // ADT -> its Drop::drop method
	copyAdts  map[base.DefId]bool
	useCloned map[base.DefId]bool // ADTs implementing UseCloned
	assoc     map[base.DefId]*ty.AssocItem
	assocOf   map[base.DefId][]*ty.AssocItem // trait or impl -> its items
	coroKinds map[base.DefId]ty.CoroutineKind
	thirs     map[base.DefId]middle.ThirBody
	owners    map[base.DefId]*hir.OwnerInfo
	trees     map[base.DefId]*middle.ScopeTree // by typeck root
	typeck    map[base.DefId]*ty.TypeckResults // by typeck root
	byName    map[string]base.DefId
	lang      *middle.LangItems

	// The prelude every source file starts with.
	D                  *ty.AdtDef
	DTy                *ty.Ty
	mk, useD, id, cond base.DefId
	dDrop              base.DefId
	// Shared ADTs (declared by the files that use them).
	Opt, E, S, S3, P2, Flow, DOpt, Counter                 *ty.AdtDef
	OptTy, ETy, STy, S3Ty, P2Ty, FlowTy, DOptTy, CounterTy *ty.Ty
	// Shared helpers.
	call0, callMut, callOnce, fail, take, sGet, constK base.DefId
	// core items.
	Option                              *ty.AdtDef
	intoIter, iterNext, partialEqEq     base.DefId
	intoIterTrait, iterTrait, partialEq base.DefId
	cloneTrait, cloneFn                 base.DefId
}

// newEnv returns the environment for testdata/src/<name>.rs.
func newEnv(t *testing.T, name string, overflowChecks bool) *env {
	src, err := os.ReadFile("testdata/src/" + name + ".rs")
	if err != nil {
		t.Fatal(err)
	}
	g := &session.Graph{}
	for i, n := range []string{name, "core"} {
		g.Crates = append(g.Crates, &session.Crate{Num: base.CrateNum(i), Name: n, Edition: base.Edition2024, OverflowChecks: overflowChecks})
	}
	sm := base.NewSourceMap()
	file := sm.AddFile(name+".rs", src, 0, base.Edition2024)
	e := &env{
		t:         t,
		tcx:       middle.New(&session.Session{Graph: g, Sources: sm}),
		file:      file,
		sp:        base.Span{Lo: file.Start, Hi: file.Start + 1},
		generics:  map[base.DefId]*ty.Generics{},
		typeOf:    map[base.DefId]*ty.Ty{},
		fnSigs:    map[base.DefId]*ty.FnSig{},
		adts:      map[base.DefId]*ty.AdtDef{},
		dtors:     map[base.DefId]base.DefId{},
		copyAdts:  map[base.DefId]bool{},
		useCloned: map[base.DefId]bool{},
		assoc:     map[base.DefId]*ty.AssocItem{},
		assocOf:   map[base.DefId][]*ty.AssocItem{},
		coroKinds: map[base.DefId]ty.CoroutineKind{},
		thirs:     map[base.DefId]middle.ThirBody{},
		owners:    map[base.DefId]*hir.OwnerInfo{},
		trees:     map[base.DefId]*middle.ScopeTree{},
		typeck:    map[base.DefId]*ty.TypeckResults{},
		byName:    map[string]base.DefId{},
		lang:      middle.NewLangItems(),
	}
	e.local = e.tcx.CreateCrateRoot(0, e.sp)
	e.core = e.tcx.CreateCrateRoot(1, base.Span{})
	e.provide()
	e.defineCore()
	e.definePrelude()
	return e
}

var noGenerics = ty.NewGenerics(base.NoDef, 0, nil, false)

// provide registers the fake providers on e.tcx.
func (e *env) provide() {
	tcx := e.tcx
	middle.GenericsOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.Generics {
		if g := e.generics[d]; g != nil {
			return g
		}
		return noGenerics
	})
	middle.TypeOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.Ty {
		if t := e.typeOf[d]; t != nil {
			return t
		}
		base.Bugf("test: no type_of for %s", tcx.DefPathDebugStr(d))
		return nil
	})
	middle.FnSigQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.FnSig {
		if s := e.fnSigs[d]; s != nil {
			return s
		}
		base.Bugf("test: no fn_sig for %s", tcx.DefPathDebugStr(d))
		return nil
	})
	middle.AdtDefQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.AdtDef {
		if a := e.adts[d]; a != nil {
			return a
		}
		base.Bugf("test: no adt_def for %s", tcx.DefPathDebugStr(d))
		return nil
	})
	middle.AdtDestructorQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.Destructor {
		if m, ok := e.dtors[d]; ok {
			return &ty.Destructor{Did: m}
		}
		return nil
	})
	middle.AssociatedItemQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.AssocItem {
		if a := e.assoc[d]; a != nil {
			return a
		}
		base.Bugf("test: no associated_item for %s", tcx.DefPathDebugStr(d))
		return nil
	})
	// Impls are inherent (the Drop impl's trait is not modeled).
	middle.ImplTraitHeaderQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) *ty.ImplTraitHeader { return nil })
	middle.AssociatedItemsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.AssocItems {
		return ty.NewAssocItems(e.assocOf[d])
	})
	middle.AssociatedItemDefIdsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) []base.DefId {
		var out []base.DefId
		for _, it := range e.assocOf[d] {
			out = append(out, it.Def)
		}
		return out
	})
	middle.ParamEnvQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) ty.ParamEnv { return ty.ParamEnv{} })
	middle.ConstnessQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) ty.Constness { return ty.ConstnessNotConst })
	middle.AsyncnessQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) bool { return false })
	middle.IntrinsicQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) *ty.IntrinsicDef { return nil })
	middle.AttrsQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) []*syntax.Attribute { return nil })
	middle.CodegenFnAttrsQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) *middle.CodegenFnAttrs { return &middle.CodegenFnAttrs{} })
	middle.CrateFeaturesQuery.ProvideFor(tcx, func(*middle.Ctxt, base.CrateNum) *middle.Features { return middle.NewFeatures(nil) })
	middle.LangItemsQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) *middle.LangItems { return e.lang })
	middle.AllDiagnosticItemsQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) *middle.DiagnosticItems { return middle.NewDiagnosticItems() })
	middle.CoroutineKindQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) ty.CoroutineKind { return e.coroKinds[d] })
	middle.ThirBodyQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) middle.ThirBody {
		b, ok := e.thirs[d]
		if !ok {
			base.Bugf("test: no THIR for %s", tcx.DefPathDebugStr(d))
		}
		if b.ScopeTree == nil {
			b.ScopeTree = tcx.RegionScopeTree(d)
		}
		return b
	})
	middle.HirOwnerQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *hir.OwnerInfo { return e.owners[d] })
	middle.RegionScopeTreeQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *middle.ScopeTree {
		if t := e.trees[d]; t != nil {
			return t
		}
		return middle.NewScopeTree(hir.InvalidHirId)
	})
	middle.TypeckRootQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.TypeckResults {
		r := e.typeck[d]
		if r == nil {
			r = ty.NewTypeckResults(d)
			r.Freeze()
		}
		return r
	})
	middle.TryNormalizeGenericArgAfterErasingRegionsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, in middle.ArgInput) middle.NormalizeResult {
		return middle.NormalizeResult{Arg: in.Arg, OK: true}
	})
	middle.NeedsDropRawQuery.ProvideFor(tcx, func(_ *middle.Ctxt, in middle.TyInput) bool { return e.needsDrop(in.Ty) })
	middle.IsCopyRawQuery.ProvideFor(tcx, func(_ *middle.Ctxt, in middle.TyInput) bool { return e.isCopy(in.Ty) })
	middle.IsUseClonedRawQuery.ProvideFor(tcx, func(_ *middle.Ctxt, in middle.TyInput) bool {
		return e.isCopy(in.Ty) || in.Ty.Kind() == ty.Adt && e.useCloned[in.Ty.AdtDef().Did]
	})
	yes := func(*middle.Ctxt, middle.TyInput) bool { return true }
	// No test type implements AsyncDrop or has async drop glue.
	no := func(*middle.Ctxt, middle.TyInput) bool { return false }
	middle.IsAsyncDropRawQuery.ProvideFor(tcx, no)
	middle.NeedsAsyncDropRawQuery.ProvideFor(tcx, no)
	middle.IsSizedRawQuery.ProvideFor(tcx, yes)
	middle.IsFreezeRawQuery.ProvideFor(tcx, yes)
	middle.IsUnpinRawQuery.ProvideFor(tcx, yes)
	middle.IsUnsafeUnpinRawQuery.ProvideFor(tcx, yes)
	middle.InhabitedPredicateTypeQuery.ProvideFor(tcx, func(_ *middle.Ctxt, t *ty.Ty) *middle.InhabitedPredicate {
		if e.uninhabited(t) {
			return middle.InhabitedFalse
		}
		return middle.InhabitedTrue
	})
	middle.InhabitedPredicateForDefQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) *middle.InhabitedPredicate {
		return middle.InhabitedTrue
	})
}

// needsDrop is the fake needs_drop_raw: types containing an ADT with a
// Drop impl (D) need dropping; closures and coroutines through their
// upvars.
func (e *env) needsDrop(t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Adt:
		a := t.AdtDef()
		if _, ok := e.dtors[a.Did]; ok {
			return true
		}
		for vi := range a.Variants {
			for _, f := range a.Variants[vi].Fields {
				if e.needsDrop(ty.Instantiate(e.typeOf[f.Did], t.Args())) {
					return true
				}
			}
		}
		return false
	case ty.Tuple:
		for _, f := range t.TupleFields().Slice() {
			if e.needsDrop(f) {
				return true
			}
		}
		return false
	case ty.Array, ty.Slice:
		return e.needsDrop(t.Elem())
	case ty.Closure:
		return e.needsDrop(ty.ClosureArgs{Args: t.Args()}.TupledUpvarsTy())
	case ty.Coroutine:
		// Coroutines always need drop glue (their state may hold locals).
		return true
	}
	return false
}

// isCopy is the fake is_copy_raw: ADTs marked copy, and closures whose
// upvars are all Copy.
func (e *env) isCopy(t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Adt:
		if !e.copyAdts[t.AdtDef().Did] {
			return false
		}
		for _, a := range t.Args().Slice() {
			if a.IsType() && !e.isCopy(a.Ty()) {
				return false
			}
		}
		return true
	case ty.Tuple:
		for _, f := range t.TupleFields().Slice() {
			if !e.isCopy(f) {
				return false
			}
		}
		return true
	case ty.Array:
		return e.isCopy(t.Elem())
	case ty.Closure:
		return e.isCopy(ty.ClosureArgs{Args: t.Args()}.TupledUpvarsTy())
	}
	return middle.IsTriviallyPureCloneCopy(t)
}

// uninhabited reports types with no values: `!`, enums without variants,
// and aggregates containing those.
func (e *env) uninhabited(t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Never:
		return true
	case ty.Adt:
		a := t.AdtDef()
		if a.IsEnum() && len(a.Variants) == 0 {
			return true
		}
		if a.IsEnum() {
			return false
		}
		for _, f := range a.Variants[0].Fields {
			if e.uninhabited(ty.Instantiate(e.typeOf[f.Did], t.Args())) {
				return true
			}
		}
	case ty.Tuple:
		for _, f := range t.TupleFields().Slice() {
			if e.uninhabited(f) {
				return true
			}
		}
	}
	return false
}

// def creates a definition under parent and records it by name.
func (e *env) def(parent base.DefId, kind ty.DefPathDataKind, name string, dk base.DefKind) base.DefId {
	d := e.tcx.CreateDef(parent, ty.DefPathData{Kind: kind, Name: name}, middle.DefData{Kind: dk, Span: e.sp})
	if name != "" {
		e.byName[name] = d
	}
	return d
}

// fnItem declares a fn (or associated fn) with a signature; its type is
// the identity FnDef.
func (e *env) fnItem(parent base.DefId, name string, dk base.DefKind, inputs []*ty.Ty, output *ty.Ty) base.DefId {
	d := e.def(parent, ty.DPValueNs, name, dk)
	e.fnSigs[d] = ty.NewFnSig(inputs, output, false, ty.Safe, ty.AbiRust)
	e.typeOf[d] = ty.NewFnDef(d, e.identityArgs(d))
	return d
}

// identityArgs returns the generic parameters of d as arguments.
func (e *env) identityArgs(d base.DefId) ty.GenericArgs {
	var args []ty.GenericArg
	var collect func(def base.DefId)
	collect = func(def base.DefId) {
		gg := e.generics[def]
		if gg == nil {
			return
		}
		if gg.Parent.IsValid() {
			collect(gg.Parent)
		}
		for _, p := range gg.OwnParams {
			args = append(args, ty.TypeArg(ty.NewParam(p.Index, p.Name)))
		}
	}
	collect(d)
	return ty.NewArgs(args...)
}

// typeParams gives item own type parameters after parentCount inherited
// ones and returns their types.
func (e *env) typeParams(item, parent base.DefId, parentCount int, hasSelf bool, names ...string) []*ty.Ty {
	var own []ty.GenericParamDef
	var tys []*ty.Ty
	for i, n := range names {
		p := item
		if !(hasSelf && i == 0) {
			p = e.def(item, ty.DPTypeNs, n, base.DefTyParam)
		}
		idx := uint32(parentCount + i)
		own = append(own, ty.GenericParamDef{Name: n, Def: p, Index: idx, Kind: ty.TypeParamKind})
		tys = append(tys, ty.NewParam(idx, n))
	}
	e.generics[item] = ty.NewGenerics(parent, parentCount, own, hasSelf)
	return tys
}

// variantSpec describes a variant: name, constructor kind (hasCtor false
// for brace variants) and field names and types.
type variantSpec struct {
	name    string
	hasCtor bool
	ctor    base.CtorKind
	fields  []string
	tys     []*ty.Ty
}

func unitV(name string) variantSpec {
	return variantSpec{name: name, hasCtor: true, ctor: base.CtorConst}
}

func tupleV(name string, tys ...*ty.Ty) variantSpec {
	v := variantSpec{name: name, hasCtor: true, ctor: base.CtorFn, tys: tys}
	for i := range tys {
		v.fields = append(v.fields, string(rune('0'+i)))
	}
	return v
}

func braceV(name string, fields []string, tys ...*ty.Ty) variantSpec {
	return variantSpec{name: name, fields: fields, tys: tys}
}

// adt defines a struct (one variant named like the ADT) or enum; params
// are its type parameters.
func (e *env) adt(parent base.DefId, name string, kind ty.AdtKind, params []string, vs ...variantSpec) *ty.AdtDef {
	dk := base.DefStruct
	if kind == ty.AdtEnum {
		dk = base.DefEnum
	}
	did := e.def(parent, ty.DPTypeNs, name, dk)
	if len(params) > 0 {
		e.typeParams(did, base.NoDef, 0, false, params...)
	}
	var defs []ty.VariantDef
	for i, v := range vs {
		vdid := did
		if kind == ty.AdtEnum {
			vdid = e.def(did, ty.DPTypeNs, v.name, base.DefVariant)
			if len(params) > 0 {
				e.generics[vdid] = ty.NewGenerics(did, len(params), nil, false)
			}
		}
		vd := ty.VariantDef{Def: vdid, Name: v.name, HasCtor: v.hasCtor, CtorKind: v.ctor, Discr: ty.VariantDiscr{Kind: ty.DiscrRelative, Offset: uint32(i)}}
		if v.hasCtor {
			vd.CtorDef = e.tcx.CreateDef(vdid, ty.DefPathData{Kind: ty.DPCtor}, middle.DefData{Kind: base.DefCtor, CtorKind: v.ctor, CtorOf: ctorOf(kind), Span: e.sp})
			if len(params) > 0 {
				e.generics[vd.CtorDef] = ty.NewGenerics(did, len(params), nil, false)
			}
		}
		for j, f := range v.fields {
			fd := e.def(vdid, ty.DPValueNs, f, base.DefField)
			e.typeOf[fd] = v.tys[j]
			vd.Fields = append(vd.Fields, ty.FieldDef{Did: fd, Name: f, Value: base.NoDef})
		}
		defs = append(defs, vd)
	}
	a := ty.NewAdtDef(did, kind, defs, ty.ReprOptions{}, 0)
	e.adts[did] = a
	adtTy := ty.NewAdt(a, e.identityArgs(did))
	e.typeOf[did] = adtTy
	for _, vd := range defs {
		if !vd.HasCtor {
			continue
		}
		if vd.CtorKind == base.CtorFn {
			var ins []*ty.Ty
			for _, f := range vd.Fields {
				ins = append(ins, e.typeOf[f.Did])
			}
			e.fnSigs[vd.CtorDef] = ty.NewFnSig(ins, adtTy, false, ty.Safe, ty.AbiRust)
			e.typeOf[vd.CtorDef] = ty.NewFnDef(vd.CtorDef, e.identityArgs(did))
		} else {
			e.typeOf[vd.CtorDef] = adtTy
		}
	}
	return a
}

func ctorOf(k ty.AdtKind) base.CtorOf {
	if k == ty.AdtEnum {
		return base.CtorOfVariant
	}
	return base.CtorOfStruct
}

// withDrop gives ADT a an `impl Drop` and returns the drop method.
func (e *env) withDrop(a *ty.AdtDef) base.DefId {
	impl := e.def(e.local, ty.DPImpl, "", base.DefImpl)
	e.typeOf[impl] = ty.NewAdt(a, ty.GenericArgs{})
	m := e.fnItem(impl, "drop", base.DefAssocFn, []*ty.Ty{ty.NewMutRef(ty.NewAdt(a, ty.GenericArgs{}))}, T.Unit)
	e.dtors[a.Did] = m
	return m
}

// trait declares a trait with a Self parameter and the given extra type
// parameters, and one method whose signature is made by sig from the
// trait's parameter types.
func (e *env) trait(parent base.DefId, name string, extra []string, method string, sig func(params []*ty.Ty) ([]*ty.Ty, *ty.Ty)) (trait, m base.DefId) {
	trait = e.def(parent, ty.DPTypeNs, name, base.DefTrait)
	params := e.typeParams(trait, base.NoDef, 0, true, append([]string{"Self"}, extra...)...)
	m = e.def(trait, ty.DPValueNs, method, base.DefAssocFn)
	e.generics[m] = ty.NewGenerics(trait, len(params), nil, true)
	ins, out := sig(params)
	e.fnSigs[m] = ty.NewFnSig(ins, out, false, ty.Safe, ty.AbiRust)
	e.typeOf[m] = ty.NewFnDef(m, e.identityArgs(m))
	e.assoc[m] = &ty.AssocItem{Def: m, Kind: ty.AssocFn, Name: method, HasSelf: true, Container: ty.ContainerTrait, TraitItem: base.NoDef}
	e.assocOf[trait] = append(e.assocOf[trait], e.assoc[m])
	return trait, m
}

// genericFn declares `fn name<P>(p: P) -> out`.
func (e *env) genericFn(name string, out *ty.Ty) base.DefId {
	d := e.def(e.local, ty.DPValueNs, name, base.DefFn)
	p := e.typeParams(d, base.NoDef, 0, false, "F")
	e.fnSigs[d] = ty.NewFnSig([]*ty.Ty{p[0]}, out, false, ty.Safe, ty.AbiRust)
	e.typeOf[d] = ty.NewFnDef(d, e.identityArgs(d))
	return d
}

// defineCore defines the core items golden bodies refer to.
func (e *env) defineCore() {
	optMod := e.def(e.core, ty.DPTypeNs, "option", base.DefMod)
	tp := ty.NewParam(0, "T")
	e.Option = e.adt(optMod, "Option", ty.AdtEnum, []string{"T"}, unitV("None"), tupleV("Some", tp))
	e.lang.Set(middle.LangItemOption, e.Option.Did)

	iterMod := e.def(e.core, ty.DPTypeNs, "iter", base.DefMod)
	e.intoIterTrait, e.intoIter = e.trait(iterMod, "IntoIterator", nil, "into_iter", func(p []*ty.Ty) ([]*ty.Ty, *ty.Ty) {
		return []*ty.Ty{p[0]}, p[0]
	})
	e.iterTrait, e.iterNext = e.trait(iterMod, "Iterator", nil, "next", func(p []*ty.Ty) ([]*ty.Ty, *ty.Ty) {
		return []*ty.Ty{ty.NewMutRef(p[0])}, ty.NewAdt(e.Option, ty.NewArgsFromTys(T.I32))
	})
	e.lang.Set(middle.LangItemIntoIterIntoIter, e.intoIter)
	e.lang.Set(middle.LangItemIteratorNext, e.iterNext)

	cloneMod := e.def(e.core, ty.DPTypeNs, "clone", base.DefMod)
	e.cloneTrait, e.cloneFn = e.trait(cloneMod, "Clone", nil, "clone", func(p []*ty.Ty) ([]*ty.Ty, *ty.Ty) {
		return []*ty.Ty{ty.NewImmRef(p[0])}, p[0]
	})
	e.lang.Set(middle.LangItemClone, e.cloneTrait)

	cmpMod := e.def(e.core, ty.DPTypeNs, "cmp", base.DefMod)
	e.partialEq, e.partialEqEq = e.trait(cmpMod, "PartialEq", []string{"Rhs"}, "eq", func(p []*ty.Ty) ([]*ty.Ty, *ty.Ty) {
		return []*ty.Ty{ty.NewImmRef(p[0]), ty.NewImmRef(p[1])}, T.Bool
	})
	// `trait PartialEq<Rhs = Self>`: the default makes rustc print
	// `<str as PartialEq>::eq`.
	g := e.generics[e.partialEq]
	own := slices.Clone(g.OwnParams)
	own[1].HasDefault = true
	e.typeOf[own[1].Def] = ty.NewParam(0, "Self")
	e.generics[e.partialEq] = ty.NewGenerics(base.NoDef, 0, own, true)
	e.lang.Set(middle.LangItemPartialEq, e.partialEq)
}

// definePrelude defines the items of the prelude every source file starts
// with, and the shared ADTs and helpers of the files that declare them.
func (e *env) definePrelude() {
	l := e.local
	e.D = e.adt(l, "D", ty.AdtStruct, nil, tupleV("D", T.I32))
	e.DTy = ty.NewAdt(e.D, ty.GenericArgs{})
	e.dDrop = e.withDrop(e.D)
	e.mk = e.fnItem(l, "mk", base.DefFn, nil, e.DTy)
	e.useD = e.fnItem(l, "use_d", base.DefFn, []*ty.Ty{e.DTy}, T.Unit)
	e.id = e.fnItem(l, "id", base.DefFn, []*ty.Ty{T.I32}, T.I32)
	e.cond = e.fnItem(l, "cond", base.DefFn, nil, T.Bool)

	adtTy := func(a *ty.AdtDef) *ty.Ty { return ty.NewAdt(a, ty.GenericArgs{}) }
	e.Opt = e.adt(l, "Opt", ty.AdtEnum, nil, unitV("None"), tupleV("Some", T.I32))
	e.E = e.adt(l, "E", ty.AdtEnum, nil, unitV("A"), tupleV("B", T.I32), braceV("C", []string{"x", "y"}, T.I32, T.I32))
	e.S = e.adt(l, "S", ty.AdtStruct, nil, braceV("S", []string{"a", "b"}, T.I32, T.Bool))
	e.S3 = e.adt(l, "S3", ty.AdtStruct, nil, braceV("S3", []string{"a", "b", "c"}, T.I32, T.I32, T.I32))
	e.P2 = e.adt(l, "P2", ty.AdtStruct, nil, braceV("P2", []string{"a", "d"}, T.I32, e.DTy))
	e.Flow = e.adt(l, "Flow", ty.AdtEnum, nil, tupleV("Continue", T.I32), tupleV("Break", T.I32))
	e.DOpt = e.adt(l, "DOpt", ty.AdtEnum, nil, unitV("None"), tupleV("Some", e.DTy))
	e.Counter = e.adt(l, "Counter", ty.AdtStruct, nil, braceV("Counter", []string{"n"}, T.I32))
	e.OptTy, e.ETy, e.STy, e.S3Ty = adtTy(e.Opt), adtTy(e.E), adtTy(e.S), adtTy(e.S3)
	e.P2Ty, e.FlowTy, e.DOptTy, e.CounterTy = adtTy(e.P2), adtTy(e.Flow), adtTy(e.DOpt), adtTy(e.Counter)

	e.call0 = e.genericFn("call0", T.I32)
	e.callMut = e.genericFn("call_mut", T.Unit)
	e.callOnce = e.genericFn("call_once", T.Unit)
	e.take = e.genericFn("take", T.Unit)
	e.fail = e.fnItem(l, "fail", base.DefFn, nil, T.Never)

	impl := e.def(l, ty.DPImpl, "", base.DefImpl)
	e.typeOf[impl] = e.STy
	e.sGet = e.fnItem(impl, "get", base.DefAssocFn, []*ty.Ty{ty.NewImmRef(e.STy)}, T.I32)
	e.assoc[e.sGet] = &ty.AssocItem{Def: e.sGet, Kind: ty.AssocFn, Name: "get", HasSelf: true, Container: ty.ContainerInherentImpl, TraitItem: base.NoDef}
	e.assocOf[impl] = append(e.assocOf[impl], e.assoc[e.sGet])

	e.constK = e.def(l, ty.DPValueNs, "K", base.DefConst)
	e.typeOf[e.constK] = T.I32
}

// adtArgs returns Option<t>.
func (e *env) optionOf(t *ty.Ty) *ty.Ty { return ty.NewAdt(e.Option, ty.NewArgsFromTys(t)) }
