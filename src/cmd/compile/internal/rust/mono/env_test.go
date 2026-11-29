package mono

import (
	"encoding/binary"
	"slices"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// env is a hand-built compilation: a definition table with fake
// providers for every query the collector uses.
type env struct {
	t     *testing.T
	tcx   *middle.Ctxt
	sess  *session.Session
	roots []base.DefId

	generics     map[base.DefId]*ty.Generics
	typeOf       map[base.DefId]*ty.Ty
	sigs         map[base.DefId]*ty.FnSig
	adts         map[base.DefId]*ty.AdtDef
	mirs         map[base.DefId]*mir.Body
	shims        map[ty.InstanceKind]*mir.Body
	resolve      map[resolveKey]ty.Instance
	resolveFn    func(def base.DefId, args ty.GenericArgs) (ty.Instance, bool)
	cgAttrs      map[base.DefId]*middle.CodegenFnAttrs
	synAttrs     map[base.DefId][]*syntax.Attribute
	intrinsics   map[base.DefId]*ty.IntrinsicDef
	lang         *middle.LangItems
	vtables      map[ty.TraitRef][]middle.VtblEntry
	needsDrop    map[*ty.Ty]bool
	statics      map[base.DefId]*mir.Allocation
	consts       map[base.DefId]mir.ConstValue
	constErrs    map[base.DefId]string
	items        map[base.CrateNum]*middle.ModuleItems
	impossible   map[base.DefId]bool
	assoc        map[base.DefId]*ty.AssocItems
	replaced     map[string]bool
	libcalls     []string
	selects      map[ty.TraitRef]*middle.ImplSource
	coerce       map[base.DefId]int
	headers      map[base.DefId]*ty.ImplTraitHeader
	defaultness  map[base.DefId]ty.Defaultness
	implementors map[base.DefId]map[base.DefId]base.DefId
	imageExports symbolSet
	attrIDs      syntax.AttrIdGenerator
}

type resolveKey struct {
	def  base.DefId
	args ty.GenericArgs
}

var noGenerics = ty.NewGenerics(base.NoDef, 0, nil, false)

// newEnv creates a compilation of the given crates (the first is the root)
// producing an artifact of kind.
func newEnv(t *testing.T, kind session.CrateType, crates ...string) *env {
	g := &session.Graph{}
	for i, n := range crates {
		c := &session.Crate{Num: base.CrateNum(i), Name: n, Types: []session.CrateType{session.CrateRlib}, StableID: 0x5ab1e000 + uint64(i)}
		if i == 0 {
			c.Types = []session.CrateType{kind}
		}
		g.Crates = append(g.Crates, c)
	}
	sess := &session.Session{Graph: g, Sources: base.NewSourceMap(), Opts: session.Options{Kind: kind}}
	e := &env{
		t: t, sess: sess, tcx: middle.New(sess),
		generics: map[base.DefId]*ty.Generics{}, typeOf: map[base.DefId]*ty.Ty{}, sigs: map[base.DefId]*ty.FnSig{},
		adts: map[base.DefId]*ty.AdtDef{}, mirs: map[base.DefId]*mir.Body{}, shims: map[ty.InstanceKind]*mir.Body{},
		resolve: map[resolveKey]ty.Instance{}, cgAttrs: map[base.DefId]*middle.CodegenFnAttrs{},
		synAttrs: map[base.DefId][]*syntax.Attribute{}, intrinsics: map[base.DefId]*ty.IntrinsicDef{},
		lang: middle.NewLangItems(), vtables: map[ty.TraitRef][]middle.VtblEntry{}, needsDrop: map[*ty.Ty]bool{},
		statics: map[base.DefId]*mir.Allocation{}, consts: map[base.DefId]mir.ConstValue{}, constErrs: map[base.DefId]string{},
		items: map[base.CrateNum]*middle.ModuleItems{}, impossible: map[base.DefId]bool{},
		assoc: map[base.DefId]*ty.AssocItems{}, replaced: map[string]bool{},
		selects: map[ty.TraitRef]*middle.ImplSource{}, coerce: map[base.DefId]int{},
		headers: map[base.DefId]*ty.ImplTraitHeader{}, defaultness: map[base.DefId]ty.Defaultness{},
		implementors: map[base.DefId]map[base.DefId]base.DefId{},
	}
	for i := range crates {
		r := e.tcx.CreateCrateRoot(base.CrateNum(i), base.Span{})
		e.roots = append(e.roots, r)
		e.items[base.CrateNum(i)] = &middle.ModuleItems{CrateRoot: r}
	}
	e.install()
	return e
}

func (e *env) install() {
	tcx := e.tcx
	middle.GenericsOfQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) *ty.Generics {
		if g := e.generics[d]; g != nil {
			return g
		}
		return noGenerics
	})
	middle.TypeOfQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) *ty.Ty {
		if t := e.typeOf[d]; t != nil {
			return t
		}
		base.Bugf("test: no type_of for %v", d)
		return nil
	})
	middle.FnSigQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) *ty.FnSig {
		if s := e.sigs[d]; s != nil {
			return s
		}
		return ty.NewFnSig(nil, ty.Types.Unit, false, ty.Safe, ty.AbiRust)
	})
	middle.AdtDefQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) *ty.AdtDef {
		if a := e.adts[d]; a != nil {
			return a
		}
		base.Bugf("test: no adt_def for %v", d)
		return nil
	})
	middle.OptimizedMirQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) *mir.Body {
		if b := e.mirs[d]; b != nil {
			return b
		}
		base.Bugf("test: no MIR for %s", tcx.DefPathStr(d))
		return nil
	})
	middle.IsMirAvailableQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) bool { return e.mirs[d] != nil })
	middle.MirShimsQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, k ty.InstanceKind) *mir.Body {
		if b := e.shims[k]; b != nil {
			return b
		}
		// Shims without a registered body do nothing.
		return e.emptyBody(k.Def)
	})
	middle.ResolveInstanceRawQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, in middle.InstanceInput) middle.ResolveInstanceResult {
		if i, ok := e.resolve[resolveKey{in.Def, in.Args}]; ok {
			return middle.ResolveInstanceResult{Instance: i, OK: true}
		}
		if e.resolveFn != nil {
			if i, ok := e.resolveFn(in.Def, in.Args); ok {
				return middle.ResolveInstanceResult{Instance: i, OK: true}
			}
		}
		if dg, ok := e.lang.Get(middle.LangItemDropGlue); ok && dg == in.Def {
			t := in.Args.TypeAt(0)
			k := ty.InstanceKind{Tag: ty.InstDropGlue, Def: dg}
			if tcx.NeedsDrop(ty.FullyMonomorphized, t) {
				k.Ty = t
			}
			return middle.ResolveInstanceResult{Instance: ty.Instance{Def: k, Args: in.Args}, OK: true}
		}
		if e.intrinsics[in.Def] != nil {
			return middle.ResolveInstanceResult{Instance: ty.Instance{Def: ty.InstanceKind{Tag: ty.InstIntrinsic, Def: in.Def}, Args: in.Args}, OK: true}
		}
		return middle.ResolveInstanceResult{Instance: ty.NewInstance(in.Def, in.Args), OK: true}
	})
	middle.CodegenFnAttrsQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) *middle.CodegenFnAttrs {
		if a := e.cgAttrs[d]; a != nil {
			return a
		}
		return middle.EmptyCodegenFnAttrs
	})
	middle.AttrsQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) []*syntax.Attribute { return e.synAttrs[d] })
	middle.IntrinsicQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) *ty.IntrinsicDef { return e.intrinsics[d] })
	middle.LangItemsQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) *middle.LangItems { return e.lang })
	middle.VtableEntriesQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, tr ty.TraitRef) []middle.VtblEntry {
		if v, ok := e.vtables[tr]; ok {
			return v
		}
		base.Bugf("test: no vtable for %v", tr)
		return nil
	})
	middle.NeedsDropRawQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, in middle.TyInput) bool { return e.needsDrop[in.Ty] })
	middle.EvalStaticInitializerQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) mir.EvalStaticInitializerResult {
		if a := e.statics[d]; a != nil {
			return mir.EvalStaticInitializerResult{Alloc: a}
		}
		return mir.EvalStaticInitializerResult{Alloc: mir.NewAllocation(0, 1, true, ty.Immut)}
	})
	middle.EvalToConstValueRawQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, k mir.GlobalIdInEnv) mir.EvalToConstValueResult {
		d := k.Id.Instance.DefId()
		if msg, ok := e.constErrs[d]; ok {
			return mir.EvalToConstValueResult{Err: &mir.ErrorHandled{Kind: mir.Reported, Msg: msg}}
		}
		if v, ok := e.consts[d]; ok {
			return mir.EvalToConstValueResult{Value: v}
		}
		base.Bugf("test: no value for const %s", tcx.DefPathStr(d))
		return mir.EvalToConstValueResult{}
	})
	middle.CrateCodegenAttrItemsQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, c base.CrateNum) []base.DefId {
		var out []base.DefId
		m := e.items[c]
		for _, d := range append(slices.Clone(m.FreeItems), m.ImplItems...) {
			switch tcx.DefKind(d) {
			case base.DefGlobalAsm:
				out = append(out, d)
			case base.DefFn, base.DefAssocFn, base.DefStatic:
				if hasExportAttr(e.synAttrs[d]) {
					out = append(out, d)
				}
			}
		}
		slices.SortFunc(out, compareDefs)
		return out
	})
	middle.CrateCodegenRootsQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, c base.CrateNum) []middle.RootItem {
		var out []middle.RootItem
		for _, d := range tcx.CrateCodegenAttrItems(c) {
			if tcx.DefKind(d) == base.DefGlobalAsm {
				out = append(out, middle.RootItem{Def: d, Role: middle.RootGlobalAsm})
				continue
			}
			a := tcx.CodegenFnAttrs(d)
			r := middle.RootItem{Def: d, Generic: tcx.DefHasTypeOrConstParams(d), Linkage: a.Linkage, Symbol: a.SymbolName}
			if a.ContainsExternIndicator() {
				r.Role |= middle.RootExtern
			}
			if a.Has(middle.AttrRustcStdInternalSymbol) || a.Has(middle.AttrExternallyImplementableItem) {
				r.Role |= middle.RootStdInternal
			}
			if a.Flags&(middle.AttrUsedCompiler|middle.AttrUsedLinker) != 0 {
				r.Role |= middle.RootUsed
			}
			out = append(out, r)
		}
		return out
	})
	middle.CrateNativeLibsQuery.ProvideFor(tcx, func(*middle.Ctxt, base.CrateNum) []session.NativeLib { return nil })
	middle.DefHasTypeOrConstParamsQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) bool {
		return tcx.GenericsOf(d).RequiresMonomorphization()
	})
	middle.HirCrateItemsQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, c base.CrateNum) *middle.ModuleItems { return e.items[c] })
	middle.InstantiateAndCheckImpossibleClausesQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, k middle.DefArgs) bool { return e.impossible[k.Def] })
	middle.AssociatedItemsQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) *ty.AssocItems {
		if a := e.assoc[d]; a != nil {
			return a
		}
		return ty.NewAssocItems(nil)
	})
	middle.BackendReplacedIntrinsicsQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) map[string]bool { return e.replaced })
	middle.BackendLibcallSymbolsQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) []string { return e.libcalls })
	middle.LinkedImageExportsQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) middle.ImageExports {
		if e.imageExports == nil {
			return nil
		}
		return e.imageExports
	})
	middle.ItemCacheQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) middle.ItemCache { return nil })
	middle.DefaultnessQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) ty.Defaultness { return e.defaultness[d] })
	middle.ImplItemImplementorIdsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) map[base.DefId]base.DefId { return e.implementors[d] })
	middle.CrossCrateInlinableQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) bool { return false })
	middle.SymbolNameQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, i ty.Instance) string {
		if i.Def.Tag == ty.InstItem {
			if a := e.cgAttrs[i.Def.Def]; a != nil && a.SymbolName != "" {
				return a.SymbolName
			}
		}
		return "sym:" + tcx.InstanceString(i)
	})
	middle.CodegenSelectCandidateQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, in middle.TraitRefInput) middle.CodegenSelectResult {
		if s := e.selects[in.TraitRef]; s != nil {
			return middle.CodegenSelectResult{Source: s}
		}
		return middle.CodegenSelectResult{Err: middle.CodegenUnimplemented}
	})
	middle.ImplTraitHeaderQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) *ty.ImplTraitHeader { return e.headers[d] })
	middle.CoroutineKindQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) ty.CoroutineKind { return ty.CoroutineKind{} })
	middle.TraitDefQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) *ty.TraitDef { return &ty.TraitDef{Def: d} })
	middle.CoerceUnsizedInfoQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, impl base.DefId) ty.CustomCoerceUnsized {
		return ty.CustomCoerceUnsized{Field: e.coerce[impl]}
	})
}

// ---- definitions ----

func (e *env) def(parent base.DefId, kind ty.DefPathDataKind, name string, dk base.DefKind) base.DefId {
	return e.tcx.CreateDef(parent, ty.DefPathData{Kind: kind, Name: name}, middle.DefData{Kind: dk})
}

// free records def as a free item of its crate.
func (e *env) free(d base.DefId) base.DefId {
	m := e.items[d.Krate]
	m.FreeItems = append(m.FreeItems, d)
	return d
}

// typeParams gives item own type parameters (after parentCount inherited
// ones) and returns their types.
func (e *env) typeParams(item base.DefId, parent base.DefId, parentCount int, names ...string) []*ty.Ty {
	var own []ty.GenericParamDef
	var tys []*ty.Ty
	for i, n := range names {
		p := e.def(item, ty.DPTypeNs, n, base.DefTyParam)
		idx := uint32(parentCount + i)
		own = append(own, ty.GenericParamDef{Name: n, Def: p, Index: idx, Kind: ty.TypeParamKind})
		tys = append(tys, ty.NewParam(idx, n))
	}
	e.generics[item] = ty.NewGenerics(parent, parentCount, own, false)
	return tys
}

// fn defines a free function of crate c with type parameters params.
func (e *env) fn(c base.CrateNum, name string, params ...string) (base.DefId, []*ty.Ty) {
	d := e.free(e.def(e.roots[c], ty.DPValueNs, name, base.DefFn))
	tys := e.typeParams(d, base.NoDef, 0, params...)
	e.typeOf[d] = ty.NewFnDef(d, ty.NewArgsFromTys(tys...))
	return d, tys
}

// fnTy is the type of fn item def applied to args.
func fnTy(def base.DefId, args ...*ty.Ty) *ty.Ty { return ty.NewFnDef(def, ty.NewArgsFromTys(args...)) }

func fnOp(def base.DefId, args ...*ty.Ty) mir.Operand {
	return mir.ZeroSizedConstant(fnTy(def, args...), base.Span{})
}

// strct defines a struct with fields of the given types.
func (e *env) strct(c base.CrateNum, name string, fields ...*ty.Ty) *ty.AdtDef {
	return e.strctIn(c, name, nil, fields...)
}

func (e *env) strctIn(c base.CrateNum, name string, params []string, fields ...*ty.Ty) *ty.AdtDef {
	did := e.free(e.def(e.roots[c], ty.DPTypeNs, name, base.DefStruct))
	e.typeParams(did, base.NoDef, 0, params...)
	vd := ty.VariantDef{Def: did, Name: name}
	for i, f := range fields {
		fd := e.def(did, ty.DPValueNs, "f"+string(rune('0'+i)), base.DefField)
		e.typeOf[fd] = f
		vd.Fields = append(vd.Fields, ty.FieldDef{Did: fd, Name: "f" + string(rune('0'+i))})
	}
	a := ty.NewAdtDef(did, ty.AdtStruct, []ty.VariantDef{vd}, ty.ReprOptions{}, 0)
	e.adts[did] = a
	var ps []*ty.Ty
	for i, n := range params {
		ps = append(ps, ty.NewParam(uint32(i), n))
	}
	e.typeOf[did] = ty.NewAdt(a, ty.NewArgsFromTys(ps...))
	return a
}

// trait defines a trait of crate c with methods (taking only Self).
func (e *env) trait(c base.CrateNum, name string, methods ...string) (base.DefId, []base.DefId) {
	tr := e.free(e.def(e.roots[c], ty.DPTypeNs, name, base.DefTrait))
	self := e.def(tr, ty.DPTypeNs, "Self", base.DefTyParam)
	e.generics[tr] = ty.NewGenerics(base.NoDef, 0, []ty.GenericParamDef{{Name: "Self", Def: self, Index: 0, Kind: ty.TypeParamKind}}, true)
	var ms []base.DefId
	var items []*ty.AssocItem
	for _, m := range methods {
		md := e.def(tr, ty.DPValueNs, m, base.DefAssocFn)
		e.generics[md] = ty.NewGenerics(tr, 1, nil, true)
		e.typeOf[md] = ty.NewFnDef(md, ty.NewArgsFromTys(ty.NewParam(0, "Self")))
		ms = append(ms, md)
		items = append(items, &ty.AssocItem{Def: md, Kind: ty.AssocFn, Name: m, HasSelf: true, Container: ty.ContainerTrait})
		m := e.items[c]
		m.TraitItems = append(m.TraitItems, md)
	}
	e.assoc[tr] = ty.NewAssocItems(items)
	return tr, ms
}

// impl defines `impl trait for self` in crate c with non-generic methods.
func (e *env) impl(c base.CrateNum, trait base.DefId, self *ty.Ty, methods ...string) (base.DefId, []base.DefId) {
	impl := e.free(e.tcx.CreateDef(e.roots[c], ty.DefPathData{Kind: ty.DPImpl}, middle.DefData{Kind: base.DefImpl, ImplOfTrait: true}))
	e.typeOf[impl] = self
	e.headers[impl] = &ty.ImplTraitHeader{TraitRef: ty.NewTraitRef(trait, ty.TypeArg(self))}
	var ms []base.DefId
	for _, m := range methods {
		md := e.def(impl, ty.DPValueNs, m, base.DefAssocFn)
		e.typeOf[md] = ty.NewFnDef(md, ty.GenericArgs{})
		ms = append(ms, md)
		mi := e.items[c]
		mi.ImplItems = append(mi.ImplItems, md)
	}
	return impl, ms
}

// static defines a static of crate c with type t and initializer memory.
func (e *env) static(c base.CrateNum, name string, t *ty.Ty, init *mir.Allocation) base.DefId {
	d := e.free(e.def(e.roots[c], ty.DPValueNs, name, base.DefStatic))
	e.typeOf[d] = t
	if init != nil {
		e.statics[d] = init
	}
	return d
}

// attr gives def a syntactic word attribute (`#[name]`) and codegen
// attributes a.
func (e *env) attr(def base.DefId, name string, a *middle.CodegenFnAttrs) {
	e.synAttrs[def] = append(e.synAttrs[def], syntax.MkAttrWord(&e.attrIDs, syntax.AttrOuter, name, base.Span{}, base.Edition2021))
	e.cgAttrs[def] = a
}

func (e *env) crateAttr(c base.CrateNum, name string) {
	r := e.roots[c]
	e.synAttrs[r] = append(e.synAttrs[r], syntax.MkAttrWord(&e.attrIDs, syntax.AttrInner, name, base.Span{}, base.Edition2021))
}

// langFn defines a non-generic lang item fn with an empty body.
func (e *env) langFn(c base.CrateNum, item middle.LangItem, name string) base.DefId {
	d, _ := e.fn(c, name)
	e.lang.Set(item, d)
	e.body(d).ret()
	return d
}

// ---- allocations ----

// memWithPtrs returns interned memory holding pointers to targets.
func (e *env) memWithPtrs(targets ...mir.AllocId) *mir.Allocation {
	a := mir.NewAllocation(uint64(8*len(targets)), 8, true, ty.Immut)
	for i, id := range targets {
		binary.LittleEndian.PutUint64(a.Bytes[8*i:], 0)
		a.Provenance.InsertPtr(uint64(8*i), mir.CtfeProvenance(id))
	}
	return a
}

func (e *env) fnAlloc(i ty.Instance) mir.AllocId { return e.tcx.AllocMap().ReserveAndSetFnAlloc(i, 0) }
func (e *env) staticAlloc(d base.DefId) mir.AllocId {
	return e.tcx.AllocMap().ReserveAndSetStaticAlloc(d)
}
func (e *env) memAlloc(a *mir.Allocation) mir.AllocId {
	return e.tcx.AllocMap().ReserveAndSetMemoryDedup(a, 0)
}

func ptrConst(id mir.AllocId, t *ty.Ty) mir.Operand {
	return mir.ConstFromScalar(t, mir.Scalar{IsPtr: true, PtrSize: 8, Ptr: mir.Pointer{Prov: mir.CtfeProvenance(id)}}, base.Span{})
}

// ---- bodies ----

// fb builds a MIR body.
type fb struct {
	e    *env
	body *mir.Body
}

func (e *env) newBody(def base.DefId, ret *ty.Ty, args ...*ty.Ty) *mir.Body {
	locals := []mir.LocalDecl{mir.NewLocalDecl(ret, base.Span{})}
	for _, a := range args {
		locals = append(locals, mir.NewLocalDecl(a, base.Span{}))
	}
	return mir.NewBody(mir.ItemSource(def), nil, []mir.SourceScopeData{{ParentScope: mir.NoSourceScope, InlinedParentScope: mir.NoSourceScope}}, locals, len(args), nil, base.Span{}, nil)
}

// body starts the body of fn def returning unit with the given argument
// types and registers it.
func (e *env) body(def base.DefId, args ...*ty.Ty) *fb {
	b := e.newBody(def, ty.Types.Unit, args...)
	e.mirs[def] = b
	return &fb{e: e, body: b}
}

// shim starts and registers the body of shim kind k.
func (e *env) shim(k ty.InstanceKind, args ...*ty.Ty) *fb {
	b := e.newBody(k.Def, ty.Types.Unit, args...)
	e.shims[k] = b
	return &fb{e: e, body: b}
}

func (e *env) emptyBody(def base.DefId) *mir.Body {
	b := e.newBody(def, ty.Types.Unit)
	b.BasicBlocks.Push(mir.BasicBlockData{Terminator: &mir.Terminator{Kind: &mir.Return{}}})
	return b
}

func (f *fb) local(t *ty.Ty) mir.Local {
	f.body.LocalDecls = append(f.body.LocalDecls, mir.NewLocalDecl(t, base.Span{}))
	f.body.IsPolymorphic = f.body.HasParam()
	return mir.Local(len(f.body.LocalDecls) - 1)
}

func (f *fb) next() mir.BasicBlock { return mir.BasicBlock(f.body.BasicBlocks.Len() + 1) }

// call appends a block calling fn and continuing in the next block.
func (f *fb) call(fn mir.Operand, args ...mir.Operand) *fb {
	dest := f.local(ty.Types.Unit)
	c := &mir.Call{Func: fn, Destination: mir.PlaceFromLocal(dest), Target: f.next(), Unwind: mir.UnwindActionContinue}
	for _, a := range args {
		c.Args = append(c.Args, mir.Spanned[mir.Operand]{Node: a})
	}
	return f.term(c)
}

// stmt appends a block with statement s, falling through.
func (f *fb) stmt(s ...mir.Statement) *fb {
	f.body.BasicBlocks.Push(mir.BasicBlockData{Statements: s, Terminator: &mir.Terminator{Kind: &mir.Goto{Target: f.next()}}})
	f.body.IsPolymorphic = f.body.HasParam()
	return f
}

// term appends a block ending in k (which must continue to the next
// block if it continues at all).
func (f *fb) term(k mir.TerminatorKind) *fb {
	f.body.BasicBlocks.Push(mir.BasicBlockData{Terminator: &mir.Terminator{Kind: k}})
	f.body.IsPolymorphic = f.body.HasParam()
	return f
}

// drop appends a block dropping a fresh local of type t.
func (f *fb) drop(t *ty.Ty) *fb {
	l := f.local(t)
	return f.term(&mir.Drop{Place: mir.PlaceFromLocal(l), Target: f.next(), Unwind: mir.UnwindActionContinue})
}

// assign appends `_n = rv` for a fresh local of type t.
func (f *fb) assign(t *ty.Ty, rv mir.Rvalue) *fb {
	l := f.local(t)
	return f.stmt(mir.NewAssign(mir.SourceInfo{}, mir.PlaceFromLocal(l), rv))
}

func (f *fb) ret() *fb {
	f.body.BasicBlocks.Push(mir.BasicBlockData{Terminator: &mir.Terminator{Kind: &mir.Return{}}})
	f.body.IsPolymorphic = f.body.HasParam()
	return f
}

// ---- running ----

func (e *env) collect(cfg config) *Collection { return collectWith(e.tcx, cfg) }

// itemStrings returns the printed items of a collection.
func (e *env) itemStrings(c *Collection) []string {
	var out []string
	for _, it := range c.Items {
		out = append(out, e.tcx.MonoItemString(it))
	}
	return out
}

func (e *env) wantItems(c *Collection, want ...string) {
	e.t.Helper()
	got := map[string]bool{}
	for _, s := range e.itemStrings(c) {
		if got[s] {
			e.t.Errorf("duplicate item %s", s)
		}
		got[s] = true
	}
	wantSet := map[string]bool{}
	for _, w := range want {
		wantSet[w] = true
		if !got[w] {
			e.t.Errorf("missing item %q", w)
		}
	}
	for s := range got {
		if !wantSet[s] {
			e.t.Errorf("unexpected item %q", s)
		}
	}
	if e.t.Failed() {
		e.t.Logf("items:\n%s", strings.Join(e.itemStrings(c), "\n"))
	}
}

func (e *env) noErrors(c *Collection) {
	e.t.Helper()
	for _, err := range c.Errors {
		e.t.Errorf("unexpected error: %s", err.Msg)
	}
}

// exportAttrNames are the attributes that can make an item a root; `lang`
// only for the weak lang items (weakLangItems).
var exportAttrNames = []string{
	"no_mangle", "export_name", "rustc_std_internal_symbol", "linkage", "used", "panic_handler",
}

// weakLangItems are the lang items that get a fixed symbol and the
// rustc_std_internal_symbol treatment (rustc WEAK_LANG_ITEMS).
var weakLangItems = []string{"panic_impl", "eh_personality"}

// hasExportAttr reports the attributes that put an item into
// crate_codegen_attr_items (the fake of Resolve's table).
func hasExportAttr(attrs []*syntax.Attribute) bool {
	for _, a := range attrs {
		n, ok := a.Name()
		if !ok {
			continue
		}
		if slices.Contains(exportAttrNames, n) {
			return true
		}
		if n == "lang" {
			if v, ok := a.ValueStr(); ok && slices.Contains(weakLangItems, v) {
				return true
			}
		}
	}
	return false
}

// symbolSet is a fake image export table.
type symbolSet map[string]bool

func (s symbolSet) Defines(sym string) bool { return s[sym] }
