package tyutil

// A fake compilation ("world") for the tests: items written in the Rust
// subset of testlang_test.go are lowered to the ty data the item queries
// return; trait solving is the real package traits.

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/traits"
	"cmd/compile/internal/rust/ty"
)

var (
	provideOnce sync.Once
	worldCrates atomic.Int32
)

type defInfo struct {
	generics     *ty.Generics
	preds        *ty.GenericPredicates
	supers       []ty.SpannedPredicate
	itemBounds   []ty.SpannedPredicate
	typeOf       *ty.Ty
	sig          *ty.FnSig
	adt          *ty.AdtDef
	traitDef     *ty.TraitDef
	header       *ty.ImplTraitHeader
	assocIDs     []base.DefId
	assoc        *ty.AssocItem
	implementors map[base.DefId]base.DefId
	defaultness  ty.Defaultness
	cg           *middle.CodegenFnAttrs
	attrs        []*syntax.Attribute
	intrinsic    *ty.IntrinsicDef
	async        bool
	coroutine    ty.CoroutineKind
	visibility   ty.Visibility
	// lowering state
	item      *rItem
	fn        *rFn
	aty       *rAssocTy
	cst       *rConst
	module    base.DefId
	params    map[string]*ty.Ty
	paramDefs []base.DefId
}

type world struct {
	t        testing.TB
	tcx      *middle.Ctxt
	names    map[string]base.DefId
	aliases  map[string]*rItem
	info     map[base.DefId]*defInfo
	lang     *middle.LangItems
	features map[base.CrateNum][]string
	impls    []base.DefId
	order    []base.DefId // items in creation order
	crates   []string
	files    []*rFile

	timplsMu sync.Mutex
	timpls   map[base.DefId]*ty.TraitImpls
}

type crateSrc struct{ name, src string }

// newWorld builds a world from the prelude crate "core" and the given
// crates (each may use the previous ones).
func newWorld(t testing.TB, crates ...crateSrc) *world {
	t.Helper()
	provideOnce.Do(func() {
		Provide()
		traits.Register()
	})
	all := append([]crateSrc{{"core", preludeSrc}}, crates...)
	// Types are interned globally by DefId, so every world uses fresh
	// crate numbers: AdtDefs of different worlds never alias.
	first := int(worldCrates.Add(int32(len(all)))) - len(all)
	g := &session.Graph{}
	for i := range first {
		g.Crates = append(g.Crates, &session.Crate{Num: base.CrateNum(i), Name: fmt.Sprintf("unused%d", i)})
	}
	for i, c := range all {
		g.Crates = append(g.Crates, &session.Crate{Num: base.CrateNum(first + i), Name: c.name})
	}
	w := &world{
		t:        t,
		tcx:      middle.New(&session.Session{Graph: g}),
		names:    map[string]base.DefId{},
		aliases:  map[string]*rItem{},
		info:     map[base.DefId]*defInfo{},
		lang:     middle.NewLangItems(),
		features: map[base.CrateNum][]string{},
		timpls:   map[base.DefId]*ty.TraitImpls{},
	}
	for i, c := range all {
		f := parseRust(c.src)
		addDerives(f)
		w.files = append(w.files, f)
		w.features[base.CrateNum(first+i)] = f.features
		root := w.tcx.CreateCrateRoot(base.CrateNum(first+i), base.Span{})
		w.info[root] = &defInfo{}
		w.declare(root, root, f.items)
	}
	w.install()
	for _, d := range w.order {
		w.lowerGenerics(d)
		if it := w.info[d].item; it != nil && it.kind == "trait" {
			w.info[d].traitDef = &ty.TraitDef{Def: d, HasAutoImpl: it.isAuto, IsMarker: hasRAttr(it.attrs, "marker"),
				ForceDynIncompatible: hasRAttr(it.attrs, "rustc_dyn_incompatible_trait"),
				ParenSugar:           hasRAttr(it.attrs, "rustc_paren_sugar")}
		}
	}
	for _, d := range w.order {
		w.lowerItem(d)
	}
	return w
}

// addDerives expands `#[derive(Clone, Copy)]` into impls.
func addDerives(f *rFile) {
	var add func(items []*rItem) []*rItem
	add = func(items []*rItem) []*rItem {
		var extra []*rItem
		for _, it := range items {
			if it.kind == "mod" {
				it.items = add(it.items)
			}
			for _, a := range it.attrs {
				if a.name != "derive" {
					continue
				}
				for _, tr := range a.args {
					var ps, args []string
					for _, gp := range it.generics {
						ps = append(ps, gp.name+": "+tr)
						args = append(args, gp.name)
					}
					body := "{}"
					if tr == "Clone" {
						body = "{ fn clone(&self) -> Self { loop {} } }"
					}
					src := fmt.Sprintf("impl<%s> %s for %s<%s> %s", strings.Join(ps, ", "), tr, it.name, strings.Join(args, ", "), body)
					extra = append(extra, parseRust(src).items...)
				}
			}
		}
		return append(items, extra...)
	}
	f.items = add(f.items)
}

func (w *world) create(parent base.DefId, kind base.DefKind, dp ty.DefPathDataKind, name string, tmpl middle.DefData) base.DefId {
	tmpl.Kind = kind
	d := w.tcx.CreateDef(parent, ty.DefPathData{Kind: dp, Name: name}, tmpl)
	w.info[d] = &defInfo{}
	return d
}

func (w *world) declareParams(owner base.DefId, gps []rParam) {
	for _, gp := range gps {
		k := base.DefTyParam
		if gp.isConst {
			k = base.DefConstParam
		}
		pd := w.create(owner, k, ty.DPTypeNs, gp.name, middle.DefData{})
		w.info[owner].paramDefs = append(w.info[owner].paramDefs, pd)
	}
}

func (w *world) declare(module, parent base.DefId, items []*rItem) {
	for _, it := range items {
		var d base.DefId
		switch it.kind {
		case "mod":
			d = w.create(parent, base.DefMod, ty.DPTypeNs, it.name, middle.DefData{})
			w.declare(d, d, it.items)
			continue
		case "alias":
			w.aliases[it.name] = it
			continue
		case "trait":
			d = w.create(parent, base.DefTrait, ty.DPTypeNs, it.name, middle.DefData{})
			w.declareParams(d, it.generics)
			for i := range it.types {
				a := w.create(d, base.DefAssocTy, ty.DPTypeNs, it.types[i].name, middle.DefData{})
				w.info[a].aty = &it.types[i]
				w.declareParams(a, it.types[i].generics)
				w.info[d].assocIDs = append(w.info[d].assocIDs, a)
			}
			for i := range it.consts {
				a := w.create(d, base.DefAssocConst, ty.DPValueNs, it.consts[i].name, middle.DefData{})
				w.info[a].cst = &it.consts[i]
				w.info[d].assocIDs = append(w.info[d].assocIDs, a)
			}
			for i := range it.fns {
				a := w.create(d, base.DefAssocFn, ty.DPValueNs, it.fns[i].name, middle.DefData{})
				w.info[a].fn = &it.fns[i]
				w.declareParams(a, it.fns[i].generics)
				w.info[d].assocIDs = append(w.info[d].assocIDs, a)
			}
		case "struct", "union", "enum":
			k := map[string]base.DefKind{"struct": base.DefStruct, "union": base.DefUnion, "enum": base.DefEnum}[it.kind]
			d = w.create(parent, k, ty.DPTypeNs, it.name, middle.DefData{})
			w.declareParams(d, it.generics)
		case "impl":
			d = w.create(parent, base.DefImpl, ty.DPImpl, "", middle.DefData{ImplOfTrait: it.trait != nil})
			w.declareParams(d, it.generics)
			for i := range it.types {
				a := w.create(d, base.DefAssocTy, ty.DPTypeNs, it.types[i].name, middle.DefData{})
				w.info[a].aty = &it.types[i]
				w.info[d].assocIDs = append(w.info[d].assocIDs, a)
			}
			for i := range it.consts {
				a := w.create(d, base.DefAssocConst, ty.DPValueNs, it.consts[i].name, middle.DefData{})
				w.info[a].cst = &it.consts[i]
				w.info[d].assocIDs = append(w.info[d].assocIDs, a)
			}
			for i := range it.fns {
				a := w.create(d, base.DefAssocFn, ty.DPValueNs, it.fns[i].name, middle.DefData{})
				w.info[a].fn = &it.fns[i]
				w.declareParams(a, it.fns[i].generics)
				w.info[d].assocIDs = append(w.info[d].assocIDs, a)
			}
			if it.trait != nil {
				w.impls = append(w.impls, d)
			}
		case "fn":
			d = w.create(parent, base.DefFn, ty.DPValueNs, it.name, middle.DefData{})
			w.info[d].fn = it.fn
			w.declareParams(d, it.fn.generics)
		}
		w.info[d].item = it
		w.info[d].module = module
		if it.name != "" {
			w.names[it.name] = d
		}
		w.order = append(w.order, d)
		for _, a := range it.attrs {
			if a.name == "lang" {
				l, ok := middle.LangItemFromName(a.value)
				if !ok {
					panic("unknown lang item " + a.value)
				}
				w.lang.Set(l, d)
			}
		}
		for _, a := range w.info[d].assocIDs {
			w.info[a].module = module
			w.order = append(w.order, a)
			var attrs []rAttr
			if f := w.info[a].fn; f != nil {
				attrs = f.attrs
			}
			for _, at := range attrs {
				if at.name == "lang" {
					l, _ := middle.LangItemFromName(at.value)
					w.lang.Set(l, a)
				}
			}
		}
	}
}

func (w *world) ownParams(d base.DefId, gps []rParam, start int) []ty.GenericParamDef {
	var out []ty.GenericParamDef
	defs := w.info[d].paramDefs
	for i, gp := range gps {
		k := ty.TypeParamKind
		if gp.isConst {
			k = ty.ConstParamKind
		}
		out = append(out, ty.GenericParamDef{Name: gp.name, Def: defs[i], Index: uint32(start + i), Kind: k})
	}
	return out
}

func (w *world) lowerGenerics(d base.DefId) {
	in := w.info[d]
	kind := w.tcx.DefKind(d)
	var gps []rParam
	switch {
	case in.fn != nil:
		gps = in.fn.generics
	case in.aty != nil:
		gps = in.aty.generics
	case in.item != nil:
		gps = in.item.generics
	}
	switch kind {
	case base.DefTrait:
		own := append([]ty.GenericParamDef{{Name: "Self", Def: d, Index: 0}}, w.ownParams(d, gps, 1)...)
		in.generics = ty.NewGenerics(base.NoDef, 0, own, true)
	case base.DefAssocFn, base.DefAssocTy, base.DefAssocConst:
		p := w.tcx.Parent(d)
		pg := w.info[p].generics
		in.generics = ty.NewGenerics(p, pg.Count(), w.ownParams(d, gps, pg.Count()), pg.HasSelf)
	default:
		in.generics = ty.NewGenerics(base.NoDef, 0, w.ownParams(d, gps, 0), false)
	}
	in.params = map[string]*ty.Ty{}
	for i := range in.generics.OwnParams {
		p := &in.generics.OwnParams[i]
		if p.Kind == ty.TypeParamKind {
			in.params[p.Name] = ty.NewParam(p.Index, p.Name)
		}
	}
}

// scope is the name environment of type lowering.
type scope struct {
	w      *world
	defs   []base.DefId // innermost last
	selfTy *ty.Ty
	trait  base.DefId // enclosing trait, for Self::Assoc
}

func (w *world) scopeOf(d base.DefId) *scope {
	sc := &scope{w: w}
	var chain []base.DefId
	for x := d; ; {
		if in := w.info[x]; in != nil && in.generics != nil {
			chain = append([]base.DefId{x}, chain...)
		}
		p, ok := w.tcx.OptParent(x)
		if !ok || w.tcx.DefKind(x) == base.DefMod {
			break
		}
		switch w.tcx.DefKind(p) {
		case base.DefTrait, base.DefImpl:
			x = p
			continue
		}
		break
	}
	sc.defs = chain
	for _, x := range chain {
		switch w.tcx.DefKind(x) {
		case base.DefTrait:
			sc.selfTy = ty.Types.SelfParam
			sc.trait = x
		case base.DefImpl:
			sc.selfTy = nil // set by lowerItem once lowered
		}
	}
	return sc
}

func (sc *scope) param(name string) *ty.Ty {
	for i := len(sc.defs) - 1; i >= 0; i-- {
		if t := sc.w.info[sc.defs[i]].params[name]; t != nil {
			return t
		}
	}
	return nil
}

var primTys = map[string]*ty.Ty{
	"bool": ty.Types.Bool, "char": ty.Types.Char, "str": ty.Types.Str,
	"i8": ty.Types.I8, "i16": ty.Types.I16, "i32": ty.Types.I32, "i64": ty.Types.I64, "i128": ty.Types.I128, "isize": ty.Types.Isize,
	"u8": ty.Types.U8, "u16": ty.Types.U16, "u32": ty.Types.U32, "u64": ty.Types.U64, "u128": ty.Types.U128, "usize": ty.Types.Usize,
	"f32": ty.Types.F32, "f64": ty.Types.F64,
}

func (sc *scope) lowerTy(t *rType) *ty.Ty {
	w := sc.w
	switch t.kind {
	case "ref":
		m := ty.Immut
		if t.mut {
			m = ty.Mut
		}
		return ty.NewRef(sc.lowerTy(t.elems[0]), m)
	case "ptr":
		m := ty.Immut
		if t.mut {
			m = ty.Mut
		}
		return ty.NewPtr(sc.lowerTy(t.elems[0]), m)
	case "tuple":
		var es []*ty.Ty
		for _, e := range t.elems {
			es = append(es, sc.lowerTy(e))
		}
		return ty.NewTup(es...)
	case "array":
		var n uint64
		fmt.Sscan(strings.TrimSuffix(t.n, "usize"), &n)
		return ty.NewArrayUsize(sc.lowerTy(t.elems[0]), n)
	case "slice":
		return ty.NewSlice(sc.lowerTy(t.elems[0]))
	case "never":
		return ty.Types.Never
	case "fnptr":
		var ins []*ty.Ty
		for _, e := range t.elems {
			ins = append(ins, sc.lowerTy(e))
		}
		out := ty.Types.Unit
		if t.self != nil {
			out = sc.lowerTy(t.self)
		}
		return ty.NewFnPtr(ty.NewFnSig(ins, out, false, ty.Safe, ty.AbiRust))
	case "dyn":
		var eps []ty.ExistentialPredicate
		dummy := ty.Types.TraitObjectDummySelf
		for _, b := range t.bounds {
			if b.maybe {
				continue
			}
			for _, p := range sc.lowerBound(dummy, b.path) {
				if tp, ok := p.AsTrait(); ok {
					if w.tcx.TraitIsAuto(tp.Def()) {
						eps = append(eps, ty.ExAutoTraitPred(tp.Def()))
					} else {
						eps = append(eps, ty.ExTraitPred(ty.ErasingSelf(tp.TraitRef)))
					}
				} else if pp, ok := p.AsProjection(); ok {
					eps = append(eps, ty.ExProjectionPred(ty.ProjectionErasingSelf(pp)))
				}
			}
		}
		return ty.NewDynamic(ty.NewExistentialPredicates(eps...))
	case "qpath":
		self := sc.lowerTy(t.self)
		tr := sc.lowerBound(self, t.trait)[0].Trait().TraitRef
		return ty.NewProjection(w.findAssoc(tr.Def, t.assoc), tr.Args)
	case "assoc":
		if t.self.path.name == "Self" && sc.trait.IsValid() {
			tr := ty.IdentityTraitRef(w.tcx, sc.trait)
			return w.projectFrom(tr, t.assoc)
		}
		base := sc.lowerTy(t.self)
		// T::Assoc: find a bound on T in scope.
		for _, d := range sc.defs {
			for _, sp := range w.info[d].preds.Predicates {
				if tp, ok := sp.Pred.AsTrait(); ok && tp.SelfTy() == base {
					if a, ok := w.findAssocOpt(tp.Def(), t.assoc); ok {
						return ty.NewProjection(a, tp.TraitRef.Args.Prefix(w.tcx.GenericsOf(w.tcx.Parent(a)).Count()))
					}
				}
			}
		}
		panic("testlang: cannot resolve " + t.assoc)
	case "infer":
		panic("testlang: `_` in item signature")
	}
	pa := t.path
	if pa.name == "Self" && len(pa.args) == 0 {
		if sc.selfTy == nil {
			panic("testlang: Self outside trait/impl")
		}
		return sc.selfTy
	}
	if p := sc.param(pa.name); p != nil {
		return p
	}
	if p, ok := primTys[pa.name]; ok {
		return p
	}
	if a, ok := w.aliases[pa.name]; ok {
		return (&scope{w: w}).lowerTy(a.aliased)
	}
	d, ok := w.names[pa.name]
	if !ok {
		panic("testlang: unknown type " + pa.name)
	}
	var args []ty.GenericArg
	for _, a := range pa.args {
		if a.kind == "const" {
			var n uint64
			fmt.Sscan(strings.TrimSuffix(a.n, "usize"), &n)
			args = append(args, ty.ConstArg(ty.NewUsizeConst(n)))
			continue
		}
		args = append(args, ty.TypeArg(sc.lowerTy(a)))
	}
	// Fill parameters with defaults (concrete types only).
	for _, gp := range w.info[d].item.generics[len(args):] {
		if gp.def == nil {
			panic("testlang: missing generic argument for " + pa.name)
		}
		args = append(args, ty.TypeArg((&scope{w: w}).lowerTy(gp.def)))
	}
	return ty.NewAdt(w.adtStub(d), ty.NewArgs(args...))
}

// adtStub returns the AdtDef of d, creating it before fields are known
// (fields are filled in lowerItem; AdtDef is a pointer).
func (w *world) adtStub(d base.DefId) *ty.AdtDef {
	in := w.info[d]
	if in.adt == nil {
		k := map[base.DefKind]ty.AdtKind{base.DefStruct: ty.AdtStruct, base.DefUnion: ty.AdtUnion, base.DefEnum: ty.AdtEnum}[w.tcx.DefKind(d)]
		var flags ty.AdtFlags
		for _, a := range in.item.attrs {
			switch {
			case a.name == "lang" && a.value == "owned_box":
				flags |= ty.AdtIsBox
			case a.name == "lang" && a.value == "manually_drop":
				flags |= ty.AdtIsManuallyDrop
			case a.name == "lang" && a.value == "phantom_data":
				flags |= ty.AdtIsPhantomData
			case a.name == "lang" && a.value == "unsafe_cell":
				flags |= ty.AdtIsUnsafeCell
			case a.name == "lang" && a.value == "pin":
				flags |= ty.AdtIsPin
			case a.name == "non_exhaustive":
				flags |= ty.AdtIsVariantListNonExhaustive
			}
		}
		vs := []ty.VariantDef{{Def: d, Name: in.item.name}}
		if k == ty.AdtEnum {
			vs = nil
		}
		in.adt = ty.NewAdtDef(d, k, vs, ty.ReprOptions{}, flags)
	}
	return in.adt
}

func (w *world) findAssocOpt(trait base.DefId, name string) (base.DefId, bool) {
	for _, d := range w.tcx.SupertraitDefIds(trait) {
		for _, a := range w.info[d].assocIDs {
			if n, _ := w.tcx.OptItemName(a); n == name && w.tcx.DefKind(a) == base.DefAssocTy {
				return a, true
			}
		}
	}
	return base.NoDef, false
}

func (w *world) findAssoc(trait base.DefId, name string) base.DefId {
	a, ok := w.findAssocOpt(trait, name)
	if !ok {
		panic("testlang: no associated type " + name)
	}
	return a
}

// projectFrom returns `<tr.Self as Tr'>::name` for the (super)trait Tr' of
// tr defining name.
func (w *world) projectFrom(tr ty.TraitRef, name string) *ty.Ty {
	for _, s := range w.tcx.Supertraits(tr) {
		for _, a := range w.info[s.Def].assocIDs {
			if n, _ := w.tcx.OptItemName(a); n == name {
				return ty.NewProjection(a, s.Args)
			}
		}
	}
	panic("testlang: no associated type " + name)
}

// lowerBound lowers `self: Path<args, Name = T>` to a trait predicate and
// projection predicates.
func (sc *scope) lowerBound(self *ty.Ty, pa *rPath) []*ty.Predicate {
	w := sc.w
	d, ok := w.names[pa.name]
	if !ok || w.tcx.DefKind(d) != base.DefTrait {
		panic("testlang: unknown trait " + pa.name)
	}
	args := []ty.GenericArg{ty.TypeArg(self)}
	if pa.paren {
		var ins []*ty.Ty
		for _, a := range pa.fnArgs {
			ins = append(ins, sc.lowerTy(a))
		}
		args = append(args, ty.TypeArg(ty.NewTup(ins...)))
	}
	for _, a := range pa.args {
		args = append(args, ty.TypeArg(sc.lowerTy(a)))
	}
	tr := ty.TraitRef{Def: d, Args: ty.NewArgs(args...)}
	out := []*ty.Predicate{tr.ToPredicate()}
	bind := func(name string, t *ty.Ty) {
		p := w.projectFrom(tr, name)
		a := p.Alias()
		out = append(out, ty.NewProjectionPredicate(ty.ProjectionPredicate{
			Alias: ty.AliasTerm{Kind: ty.ProjectionTy, Def: a.Def, Args: a.Args}, Term: ty.TypeTerm(t)}))
	}
	if pa.paren {
		ret := ty.Types.Unit
		if pa.fnRet != nil {
			ret = sc.lowerTy(pa.fnRet)
		}
		bind("Output", ret)
	}
	for _, b := range pa.bindings {
		bind(b.name, sc.lowerTy(b.ty))
	}
	return out
}

// lowerPreds lowers generic parameter bounds (with implicit Sized) and
// where clauses.
func (sc *scope) lowerPreds(d base.DefId, gps []rParam, where []rWhere) []ty.SpannedPredicate {
	w := sc.w
	var out []ty.SpannedPredicate
	add := func(ps ...*ty.Predicate) {
		for _, p := range ps {
			out = append(out, ty.SpannedPredicate{Pred: p})
		}
	}
	sized, _ := w.lang.Get(middle.LangItemSized)
	isTrait := w.tcx.DefKind(d) == base.DefTrait
	for _, gp := range gps {
		if gp.isConst {
			continue
		}
		pt := sc.param(gp.name)
		maybe := false
		for _, b := range gp.bounds {
			if b.maybe {
				maybe = true
				continue
			}
			add(sc.lowerBound(pt, b.path)...)
		}
		if !maybe && sized.IsValid() && !(isTrait && gp.name == "Self") {
			add(ty.NewTraitRef(sized, ty.TypeArg(pt)).ToPredicate())
		}
	}
	for _, wc := range where {
		self := sc.lowerTy(wc.ty)
		for _, b := range wc.bounds {
			if !b.maybe {
				add(sc.lowerBound(self, b.path)...)
			}
		}
	}
	return out
}

func (w *world) attrsOf(attrs []rAttr) []*syntax.Attribute {
	var out []*syntax.Attribute
	for _, a := range attrs {
		out = append(out, &syntax.Attribute{Kind: syntax.AttrNormal, Normal: &syntax.NormalAttr{
			Item: syntax.AttrItem{Path: syntax.PathFromIdent(base.Ident{Name: a.name})}}})
	}
	return out
}

func hasRAttr(attrs []rAttr, name string) bool {
	for _, a := range attrs {
		if a.name == name {
			return true
		}
	}
	return false
}

func (w *world) lowerSig(sc *scope, f *rFn) *ty.FnSig {
	var ins []*ty.Ty
	switch f.recv {
	case "&self":
		ins = append(ins, ty.NewImmRef(sc.selfTy))
	case "&mut self":
		ins = append(ins, ty.NewMutRef(sc.selfTy))
	case "self":
		ins = append(ins, sc.selfTy)
	case "typed":
		ins = append(ins, sc.lowerTy(f.recvTy))
	}
	for _, p := range f.params {
		ins = append(ins, sc.lowerTy(p))
	}
	out := ty.Types.Unit
	if f.ret != nil && !f.isAsync {
		out = sc.lowerTy(f.ret)
	}
	return ty.NewFnSig(ins, out, f.cvariadic, ty.Safe, ty.AbiRust)
}

func (w *world) lowerItem(d base.DefId) {
	in := w.info[d]
	tcx := w.tcx
	sc := w.scopeOf(d)
	in.cg = &middle.CodegenFnAttrs{}
	in.visibility = ty.VisPublic
	switch tcx.DefKind(d) {
	case base.DefTrait:
		it := in.item
		in.attrs = w.attrsOf(it.attrs)
		self := ty.Types.SelfParam
		var supers []ty.SpannedPredicate
		for _, b := range it.supers {
			if !b.maybe {
				for _, p := range sc.lowerBound(self, b.path) {
					supers = append(supers, ty.SpannedPredicate{Pred: p})
				}
			}
		}
		where := sc.lowerPreds(d, it.generics, it.where)
		for _, sp := range where {
			if tp, ok := sp.Pred.AsTrait(); ok && tp.SelfTy() == self {
				supers = append(supers, sp)
			}
		}
		in.supers = supers
		preds := []ty.SpannedPredicate{{Pred: ty.IdentityTraitRef(tcx, d).ToPredicate()}}
		for _, sp := range sc.lowerPreds(d, nil, nil) {
			preds = append(preds, sp)
		}
		preds = append(preds, supersNoDup(supers, where)...)
		in.preds = &ty.GenericPredicates{Parent: base.NoDef, Predicates: preds}
	case base.DefStruct, base.DefUnion, base.DefEnum:
		it := in.item
		in.attrs = w.attrsOf(it.attrs)
		adt := w.adtStub(d)
		in.preds = &ty.GenericPredicates{Parent: base.NoDef, Predicates: sc.lowerPreds(d, it.generics, it.where)}
		in.typeOf = ty.NewAdt(adt, ty.IdentityArgs(tcx, d))
		mkFields := func(owner base.DefId, fs []rField) []ty.FieldDef {
			var out []ty.FieldDef
			for _, f := range fs {
				fd := w.create(owner, base.DefField, ty.DPValueNs, f.name, middle.DefData{})
				ft := sc.lowerTy(f.ty)
				w.info[fd].typeOf = ft
				vis := ty.VisPublic
				if !f.pub {
					vis = ty.VisRestricted(in.module)
				}
				out = append(out, ty.FieldDef{Did: fd, Name: f.name, Vis: vis})
			}
			return out
		}
		if adt.IsEnum() {
			for i, v := range it.variants {
				vd := w.create(d, base.DefVariant, ty.DPTypeNs, v.name, middle.DefData{})
				adt.Variants = append(adt.Variants, ty.VariantDef{Def: vd, Name: v.name,
					Discr: ty.VariantDiscr{Kind: ty.DiscrRelative, Offset: uint32(i)}, Fields: mkFields(vd, v.fields)})
			}
		} else {
			adt.Variants[0].Fields = mkFields(d, it.fields)
		}
	case base.DefImpl:
		it := in.item
		in.attrs = w.attrsOf(it.attrs)
		sc.selfTy = sc.lowerTy(it.self)
		in.typeOf = sc.selfTy
		in.preds = &ty.GenericPredicates{Parent: base.NoDef, Predicates: sc.lowerPreds(d, it.generics, it.where)}
		in.defaultness = ty.Defaultness{Default: it.isDefault}
		if it.trait != nil {
			tr := sc.lowerBound(sc.selfTy, it.trait)[0].Trait().TraitRef
			pol := ty.ImplPositive
			if it.negative {
				pol = ty.ImplNegative
			}
			in.header = &ty.ImplTraitHeader{TraitRef: tr, Polarity: pol}
			in.implementors = map[base.DefId]base.DefId{}
			for _, a := range in.assocIDs {
				name, _ := tcx.OptItemName(a)
				var ti base.DefId
				for _, x := range w.info[tr.Def].assocIDs {
					if n, _ := tcx.OptItemName(x); n == name && tcx.DefKind(x) == tcx.DefKind(a) {
						ti = x
					}
				}
				if !ti.IsValid() {
					panic("testlang: impl item " + name + " not in trait")
				}
				in.implementors[ti] = a
			}
		}
	case base.DefAssocFn, base.DefAssocTy, base.DefAssocConst:
		w.lowerAssoc(d, sc)
	case base.DefFn:
		f := in.fn
		in.attrs = w.attrsOf(f.attrs)
		in.preds = &ty.GenericPredicates{Parent: base.NoDef, Predicates: sc.lowerPreds(d, f.generics, f.where)}
		in.sig = w.lowerSig(sc, f)
		in.typeOf = ty.NewFnDef(d, ty.IdentityArgs(tcx, d))
		in.async = f.isAsync
		w.fnAttrs(d, f)
	}
}

func supersNoDup(supers, where []ty.SpannedPredicate) []ty.SpannedPredicate {
	var out []ty.SpannedPredicate
	seen := map[*ty.Predicate]bool{}
	for _, l := range [][]ty.SpannedPredicate{supers, where} {
		for _, sp := range l {
			if !seen[sp.Pred] {
				seen[sp.Pred] = true
				out = append(out, sp)
			}
		}
	}
	return out
}

func (w *world) fnAttrs(d base.DefId, f *rFn) {
	in := w.info[d]
	if hasRAttr(f.attrs, "track_caller") {
		in.cg.Flags |= middle.AttrTrackCaller
	}
	if hasRAttr(f.attrs, "rustc_intrinsic") {
		in.intrinsic = &ty.IntrinsicDef{Name: f.name}
	}
}

func (w *world) lowerAssoc(d base.DefId, sc *scope) {
	tcx := w.tcx
	in := w.info[d]
	p := tcx.Parent(d)
	pin := w.info[p]
	inTrait := tcx.DefKind(p) == base.DefTrait
	if !inTrait {
		sc.selfTy = pin.typeOf
	}
	item := &ty.AssocItem{Def: d}
	if inTrait {
		item.Container = ty.ContainerTrait
	} else {
		item.Container = ty.ContainerTraitImpl
		for ti, ii := range pin.implementors {
			if ii == d {
				item.TraitItem = ti
			}
		}
	}
	item.Name, _ = tcx.OptItemName(d)
	switch {
	case in.fn != nil:
		f := in.fn
		item.Kind = ty.AssocFn
		item.HasSelf = f.recv != ""
		in.attrs = w.attrsOf(f.attrs)
		in.preds = &ty.GenericPredicates{Parent: p, Predicates: sc.lowerPreds(d, f.generics, f.where)}
		in.sig = w.lowerSig(sc, f)
		in.typeOf = ty.NewFnDef(d, ty.IdentityArgs(tcx, d))
		in.async = f.isAsync
		switch {
		case f.isFinal:
			in.defaultness = ty.Final
		case inTrait:
			in.defaultness = ty.Defaultness{Default: true, HasValue: f.hasBody}
		case f.isDefault:
			in.defaultness = ty.Defaultness{Default: true, HasValue: true}
		}
		w.fnAttrs(d, f)
	case in.aty != nil:
		a := in.aty
		item.Kind = ty.AssocType
		in.preds = &ty.GenericPredicates{Parent: p, Predicates: sc.lowerPreds(d, a.generics, a.where)}
		if inTrait {
			in.defaultness = ty.Defaultness{Default: true, HasValue: a.def != nil}
			proj := ty.NewProjection(d, ty.IdentityArgs(tcx, d))
			for _, b := range a.bounds {
				if !b.maybe {
					for _, pr := range sc.lowerBound(proj, b.path) {
						in.itemBounds = append(in.itemBounds, ty.SpannedPredicate{Pred: pr})
					}
				}
			}
		} else if a.isDefault {
			in.defaultness = ty.Defaultness{Default: true, HasValue: true}
		}
		if a.def != nil {
			in.typeOf = sc.lowerTy(a.def)
		}
	case in.cst != nil:
		item.Kind = ty.AssocConst
		in.preds = &ty.GenericPredicates{Parent: p}
		in.typeOf = sc.lowerTy(in.cst.ty)
		if inTrait {
			in.defaultness = ty.Defaultness{Default: true, HasValue: in.cst.hasValue}
		}
	}
	in.assoc = item
}

// install registers the fake providers on the world's context.
func (w *world) install() {
	tcx := w.tcx
	get := func(d base.DefId) *defInfo {
		in := w.info[d]
		if in == nil {
			panic(fmt.Sprintf("world: no info for %v", d))
		}
		return in
	}
	middle.LangItemsQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) *middle.LangItems { return w.lang })
	middle.GenericsOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.Generics {
		if g := get(d).generics; g != nil {
			return g
		}
		return ty.NewGenerics(base.NoDef, 0, nil, false)
	})
	middle.PredicatesOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.GenericPredicates {
		if p := get(d).preds; p != nil {
			return p
		}
		return &ty.GenericPredicates{Parent: base.NoDef}
	})
	middle.ExplicitPredicatesOfQuery.ProvideFor(tcx, func(c *middle.Ctxt, d base.DefId) *ty.GenericPredicates {
		return c.PredicatesOf(d)
	})
	middle.ExplicitSuperPredicatesOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) []ty.SpannedPredicate { return get(d).supers })
	middle.ExplicitImpliedPredicatesOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) []ty.SpannedPredicate { return get(d).supers })
	middle.ExplicitItemBoundsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) []ty.SpannedPredicate { return get(d).itemBounds })
	middle.TypeOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.Ty {
		if t := get(d).typeOf; t != nil {
			return t
		}
		panic(fmt.Sprintf("world: no type_of for %s", w.tcx.DefPathDebugStr(d)))
	})
	middle.FnSigQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.FnSig { return get(d).sig })
	middle.AdtDefQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.AdtDef { return w.adtStub(d) })
	middle.TraitDefQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.TraitDef { return get(d).traitDef })
	middle.ImplTraitHeaderQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.ImplTraitHeader { return get(d).header })
	middle.AssociatedItemDefIdsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) []base.DefId { return get(d).assocIDs })
	middle.AssociatedItemQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.AssocItem { return get(d).assoc })
	middle.AssociatedItemsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.AssocItems {
		var items []*ty.AssocItem
		for _, a := range get(d).assocIDs {
			items = append(items, get(a).assoc)
		}
		return ty.NewAssocItems(items)
	})
	middle.ImplItemImplementorIdsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) map[base.DefId]base.DefId {
		return get(d).implementors
	})
	middle.TraitImplsOfQuery.ProvideFor(tcx, func(c *middle.Ctxt, trait base.DefId) *ty.TraitImpls {
		ti := &ty.TraitImpls{}
		for _, impl := range w.impls {
			h := get(impl).header
			if h.TraitRef.Def != trait {
				continue
			}
			st, ok := ty.SimplifyTypeEnv(c, h.TraitRef.SelfTy(), ty.TreatParamsInstantiateWithInfer)
			ti.Add(impl, st, ok)
		}
		return ti
	})
	middle.ConstnessQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) ty.Constness { return ty.ConstnessNotConst })
	middle.IntrinsicQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.IntrinsicDef { return get(d).intrinsic })
	middle.DefaultnessQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) ty.Defaultness { return get(d).defaultness })
	middle.CodegenFnAttrsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *middle.CodegenFnAttrs {
		if a := get(d).cg; a != nil {
			return a
		}
		return middle.EmptyCodegenFnAttrs
	})
	middle.CrateFeaturesQuery.ProvideFor(tcx, func(_ *middle.Ctxt, c base.CrateNum) *middle.Features {
		return middle.NewFeatures(w.features[c])
	})
	middle.AttrsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) []*syntax.Attribute { return get(d).attrs })
	middle.AsyncnessQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) bool { return get(d).async })
	middle.CoroutineKindQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) ty.CoroutineKind { return get(d).coroutine })
	middle.VisibilityQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) ty.Visibility { return get(d).visibility })
}

func (w *world) req(lang string) base.DefId {
	l, _ := middle.LangItemFromName(lang)
	d, ok := w.lang.Get(l)
	if !ok {
		panic("world: no lang item " + lang)
	}
	return d
}

func (w *world) def(name string) base.DefId {
	d, ok := w.names[name]
	if !ok {
		w.t.Fatalf("world: no item %s", name)
	}
	return d
}

// item returns the associated item name of trait or impl container.
func (w *world) item(container base.DefId, name string) base.DefId {
	for _, a := range w.info[container].assocIDs {
		if n, _ := w.tcx.OptItemName(a); n == name {
			return a
		}
	}
	w.t.Fatalf("world: no item %s in %s", name, w.tcx.DefPathDebugStr(container))
	return base.NoDef
}

// ty lowers a type written in the test language at the crate root.
func (w *world) ty(src string) *ty.Ty {
	p := &rparser{toks: lexRust(src)}
	return (&scope{w: w}).lowerTy(p.ty())
}
