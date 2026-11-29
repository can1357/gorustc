package coroutine

// A hand-built compilation ("world") for the pass tests: items declared
// through the methods below get definitions and fake query providers, so
// passes run against real ty data without HIR. Types are written in rustc's
// MIR syntax and parsed by the MIR text parser of mirtext_test.go.

import (
	"strings"
	"sync/atomic"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/layout/compute"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

func init() { compute.Register() }

// worldCount gives every world its own crate number: ty interns ADT
// definitions by DefId, so worlds must not share DefIds.
var worldCount atomic.Int32

// world is a fake compilation with one crate.
type world struct {
	t     testing.TB
	tcx   *middle.Ctxt
	krate base.CrateNum
	root  base.DefId
	lang  *middle.LangItems

	names      map[string]base.DefId // items by name (types, fns, traits, consts)
	generics   map[base.DefId]*ty.Generics
	typeOf     map[base.DefId]*ty.Ty
	sigs       map[base.DefId]*ty.FnSig
	adts       map[base.DefId]*ty.AdtDef
	dtors      map[base.DefId]*ty.Destructor
	assocIDs   map[base.DefId][]base.DefId
	assoc      map[base.DefId]*ty.AssocItem
	intrinsics map[base.DefId]*ty.IntrinsicDef
	attrs      map[base.DefId]*middle.CodegenFnAttrs
	constness  map[base.DefId]ty.Constness
	// notCopy/notFreeze list ADTs (by DefId) that are not Copy / Freeze;
	// copyAdts lists ADTs that are Copy.
	copyAdts  map[base.DefId]bool
	notFreeze map[base.DefId]bool
	// promotedTy, if set, is the type the MIR parser gives `const
	// f::promoted[N]` operands (default `&i32`).
	promotedTy *ty.Ty
	// closureTys maps the span text of `{closure@SPAN}` in MIR text to the
	// closure type the parser returns ("*" matches any span).
	closureTys map[string]*ty.Ty
	// params is the generic scope used while parsing types: name -> type.
	params map[string]*ty.Ty

	// coroutineTys maps the text of a `{async fn body of f()}`-style
	// type (between the braces) to the coroutine type.
	coroutineTys map[string]*ty.Ty
	// bodyTys overrides coroutineTys while parsing the body of a def (the
	// by-move body prints its coroutine type like the by-ref one).
	bodyTys map[base.DefId]map[string]*ty.Ty
	// coroutineKinds are the coroutine kinds of closure-like defs.
	coroutineKinds map[base.DefId]ty.CoroutineKind
	// typeinfo holds the captures of closure-like defs.
	typeinfo map[base.DefId]*ty.ClosureTypeInfo
	// coroutineForClosure maps coroutine-closures to their coroutine.
	coroutineForClosure map[base.DefId]base.DefId
	// built holds the mir_built bodies.
	built map[base.DefId]*mir.Body
}

// newWorld returns a world with panic strategy p and the prelude items
// (lang items the passes need) declared.
func newWorld(t testing.TB, p session.PanicStrategy) *world {
	n := int(worldCount.Add(1))
	g := &session.Graph{}
	for i := 0; i <= n; i++ {
		g.Crates = append(g.Crates, &session.Crate{Num: base.CrateNum(i), Name: "a", OverflowChecks: true, DebugAssertions: true})
	}
	g.Root = base.CrateNum(n)
	tcx := middle.New(&session.Session{Graph: g, Sources: base.NewSourceMap(), Opts: session.Options{Panic: p}})
	w := &world{
		t: t, tcx: tcx, krate: base.CrateNum(n), lang: middle.NewLangItems(),
		names: map[string]base.DefId{}, generics: map[base.DefId]*ty.Generics{}, typeOf: map[base.DefId]*ty.Ty{},
		sigs: map[base.DefId]*ty.FnSig{}, adts: map[base.DefId]*ty.AdtDef{}, dtors: map[base.DefId]*ty.Destructor{},
		assocIDs: map[base.DefId][]base.DefId{}, assoc: map[base.DefId]*ty.AssocItem{},
		intrinsics: map[base.DefId]*ty.IntrinsicDef{}, attrs: map[base.DefId]*middle.CodegenFnAttrs{},
		constness: map[base.DefId]ty.Constness{}, copyAdts: map[base.DefId]bool{}, notFreeze: map[base.DefId]bool{},
		params: map[string]*ty.Ty{}, closureTys: map[string]*ty.Ty{},
		coroutineTys: map[string]*ty.Ty{}, bodyTys: map[base.DefId]map[string]*ty.Ty{},
		coroutineKinds: map[base.DefId]ty.CoroutineKind{}, typeinfo: map[base.DefId]*ty.ClosureTypeInfo{},
		built: map[base.DefId]*mir.Body{}, coroutineForClosure: map[base.DefId]base.DefId{},
	}
	w.root = tcx.CreateCrateRoot(w.krate, base.Span{})
	w.provide()
	w.prelude()
	return w
}

var emptyGenerics = ty.NewGenerics(base.NoDef, 0, nil, false)

func (w *world) provide() {
	tcx := w.tcx
	middle.GenericsOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.Generics {
		if g := w.generics[d]; g != nil {
			return g
		}
		return emptyGenerics
	})
	middle.TypeOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.Ty {
		if t := w.typeOf[d]; t != nil {
			return t
		}
		base.Bugf("world: no type_of for %v", d)
		return nil
	})
	middle.FnSigQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.FnSig {
		if s := w.sigs[d]; s != nil {
			return s
		}
		base.Bugf("world: no fn_sig for %v", d)
		return nil
	})
	middle.AdtDefQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.AdtDef {
		if a := w.adts[d]; a != nil {
			return a
		}
		base.Bugf("world: no adt_def for %v", d)
		return nil
	})
	middle.AdtDestructorQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.Destructor { return w.dtors[d] })
	middle.AssociatedItemDefIdsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) []base.DefId { return w.assocIDs[d] })
	middle.AssociatedItemQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.AssocItem {
		if a := w.assoc[d]; a != nil {
			return a
		}
		base.Bugf("world: %v is not an associated item", d)
		return nil
	})
	middle.IntrinsicQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.IntrinsicDef { return w.intrinsics[d] })
	middle.CodegenFnAttrsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *middle.CodegenFnAttrs {
		if a := w.attrs[d]; a != nil {
			return a
		}
		return middle.EmptyCodegenFnAttrs
	})
	middle.ConstnessQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) ty.Constness { return w.constness[d] })
	middle.LangItemsQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) *middle.LangItems { return w.lang })
	middle.AllDiagnosticItemsQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) *middle.DiagnosticItems {
		return middle.NewDiagnosticItems()
	})
	middle.ParamEnvQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) ty.ParamEnv { return ty.ParamEnv{} })
	middle.ParamEnvNormalizedForPostAnalysisQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) ty.ParamEnv { return ty.ParamEnv{} })
	middle.NeedsDropRawQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, in middle.TyInput) bool { return w.needsDrop(in.Ty) })
	middle.IsCopyRawQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, in middle.TyInput) bool { return w.isCopy(in.Ty) })
	middle.IsFreezeRawQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, in middle.TyInput) bool { return w.isFreeze(in.Ty) })
	middle.IsSizedRawQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, in middle.TyInput) bool {
		switch in.Ty.Kind() {
		case ty.Str, ty.Slice, ty.Dynamic:
			return false
		}
		return true
	})
	middle.AdtSizednessConstraintQuery.ProvideFor(tcx, func(*middle.Ctxt, middle.SizednessKey) *ty.Ty { return nil })
	w.provideCoroutine()
}

// needsDrop is the fake needs_drop_raw: structural, with destructors and
// Box always needing drop.
func (w *world) needsDrop(t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Bool, ty.Char, ty.Int, ty.Uint, ty.Float, ty.Never, ty.FnDef, ty.FnPtr, ty.RawPtr, ty.Ref, ty.Str, ty.Foreign:
		return false
	case ty.Dynamic, ty.Param, ty.Error:
		return true
	case ty.Array, ty.Slice, ty.Pat:
		if t.Kind() == ty.Array {
			if n, ok := t.ArrayLen().TryToTargetUsize(); ok && n == 0 {
				return false
			}
		}
		return w.needsDrop(t.Elem())
	case ty.Tuple:
		for _, f := range t.TupleFields().Slice() {
			if w.needsDrop(f) {
				return true
			}
		}
		return false
	case ty.Closure:
		for _, f := range t.ClosureArgs().UpvarTys() {
			if w.needsDrop(f) {
				return true
			}
		}
		return false
	case ty.Adt:
		adt := t.AdtDef()
		if adt.IsBox() || w.dtors[adt.Did] != nil {
			return true
		}
		if adt.IsManuallyDrop() || adt.IsUnion() {
			return false
		}
		for _, v := range adt.Variants {
			for _, f := range v.Fields {
				if w.needsDrop(w.tcx.TypeOfInstantiated(f.Did, t.Args())) {
					return true
				}
			}
		}
		return false
	}
	return true
}

// isCopy is the fake is_copy_raw.
func (w *world) isCopy(t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Bool, ty.Char, ty.Int, ty.Uint, ty.Float, ty.Never, ty.FnDef, ty.FnPtr, ty.RawPtr:
		return true
	case ty.Ref:
		return t.Mutbl() == ty.Immut
	case ty.Array:
		return w.isCopy(t.Elem())
	case ty.Tuple:
		for _, f := range t.TupleFields().Slice() {
			if !w.isCopy(f) {
				return false
			}
		}
		return true
	case ty.Closure:
		for _, f := range t.ClosureArgs().UpvarTys() {
			if !w.isCopy(f) {
				return false
			}
		}
		return true
	case ty.Adt:
		return w.copyAdts[t.AdtDef().Did]
	}
	return false
}

// isFreeze is the fake is_freeze_raw: ADTs listed in notFreeze (and
// anything containing them) are not Freeze.
func (w *world) isFreeze(t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Array, ty.Slice, ty.Pat:
		return w.isFreeze(t.Elem())
	case ty.Tuple:
		for _, f := range t.TupleFields().Slice() {
			if !w.isFreeze(f) {
				return false
			}
		}
	case ty.Adt:
		adt := t.AdtDef()
		if w.notFreeze[adt.Did] {
			return false
		}
		for _, v := range adt.Variants {
			for _, f := range v.Fields {
				if !w.isFreeze(w.tcx.TypeOfInstantiated(f.Did, t.Args())) {
					return false
				}
			}
		}
	case ty.Param, ty.Dynamic:
		return false
	}
	return true
}

// def creates a definition under parent and records it by name.
func (w *world) def(parent base.DefId, ns ty.DefPathDataKind, name string, dk base.DefKind) base.DefId {
	d := w.tcx.CreateDef(parent, ty.DefPathData{Kind: ns, Name: name}, middle.DefData{Kind: dk})
	if name != "" {
		w.names[name] = d
	}
	return d
}

// lookup returns the item named name.
func (w *world) lookup(name string) base.DefId {
	d, ok := w.names[name]
	if !ok {
		w.t.Fatalf("world: no item %q", name)
	}
	return d
}

// setGenerics gives item own type parameters (names; "A=Global" gives a
// default) after the parent's, and returns the parameter types. The
// parameters stay in scope for parsing until the next setGenerics.
func (w *world) setGenerics(item, parent base.DefId, names ...string) []*ty.Ty {
	parentCount := 0
	hasSelf := false
	w.params = map[string]*ty.Ty{}
	if parent.IsValid() {
		pg := w.tcx.GenericsOf(parent)
		parentCount = pg.Count()
		hasSelf = pg.HasSelf
		for i := range parentCount {
			p := pg.ParamAt(w.tcx, i)
			w.params[p.Name] = ty.NewParam(p.Index, p.Name)
		}
	}
	var own []ty.GenericParamDef
	var tys []*ty.Ty
	var defaults []string
	for i, n := range names {
		name, dflt, hasDefault := strings.Cut(n, "=")
		p := w.tcx.CreateDef(item, ty.DefPathData{Kind: ty.DPTypeNs, Name: name}, middle.DefData{Kind: base.DefTyParam})
		idx := uint32(parentCount + i)
		own = append(own, ty.GenericParamDef{Name: name, Def: p, Index: idx, Kind: ty.TypeParamKind, HasDefault: hasDefault})
		pt := ty.NewParam(idx, name)
		w.params[name] = pt
		tys = append(tys, pt)
		defaults = append(defaults, dflt)
	}
	if parent.IsValid() || len(own) > 0 {
		w.generics[item] = ty.NewGenerics(parent, parentCount, own, hasSelf)
	}
	for i, d := range defaults {
		if own[i].HasDefault {
			w.typeOf[own[i].Def] = w.ty(d)
		}
	}
	return tys
}

// ty parses a type in rustc syntax in the current generic scope.
func (w *world) ty(s string) *ty.Ty {
	p := newMirParser(w, s)
	t := p.parseTy()
	p.expectEOF()
	return t
}

// field is a named field of a struct or variant ("" names make tuple
// fields 0, 1, ...).
type field struct{ name, ty string }

// variantSpec describes an enum variant: tuple variants have unnamed
// fields, unit variants none; brace sets struct-like syntax.
type variantSpec struct {
	name   string
	brace  bool
	fields []field
}

// adt declares a struct (one variant named like it), union or enum with
// type parameters params. Fields are typed lazily so they may refer to
// the ADT itself or to ADTs declared later.
func (w *world) adt(name string, kind ty.AdtKind, params []string, vs ...variantSpec) *ty.AdtDef {
	dk := map[ty.AdtKind]base.DefKind{ty.AdtStruct: base.DefStruct, ty.AdtUnion: base.DefUnion, ty.AdtEnum: base.DefEnum}[kind]
	did := w.def(w.root, ty.DPTypeNs, name, dk)
	tys := w.setGenerics(did, base.NoDef, params...)
	var defs []ty.VariantDef
	for i, v := range vs {
		vdid := did
		if kind == ty.AdtEnum {
			vdid = w.tcx.CreateDef(did, ty.DefPathData{Kind: ty.DPTypeNs, Name: v.name}, middle.DefData{Kind: base.DefVariant})
		}
		vd := ty.VariantDef{Def: vdid, Name: v.name, Discr: ty.VariantDiscr{Kind: ty.DiscrRelative, Offset: uint32(i)}}
		if !v.brace && kind != ty.AdtUnion {
			vd.HasCtor = true
			vd.CtorKind = base.CtorFn
			if len(v.fields) == 0 {
				vd.CtorKind = base.CtorConst
			}
			vd.CtorDef = w.tcx.CreateDef(vdid, ty.DefPathData{Kind: ty.DPCtor}, middle.DefData{Kind: base.DefCtor, CtorKind: vd.CtorKind})
		}
		for j, f := range v.fields {
			fname := f.name
			if fname == "" {
				fname = itoa(j)
			}
			fd := w.tcx.CreateDef(vdid, ty.DefPathData{Kind: ty.DPValueNs, Name: fname}, middle.DefData{Kind: base.DefField})
			w.typeOf[fd] = w.ty(f.ty)
			vd.Fields = append(vd.Fields, ty.FieldDef{Did: fd, Name: fname, Value: base.NoDef})
		}
		defs = append(defs, vd)
	}
	var flags ty.AdtFlags
	if lang, ok := map[string]ty.AdtFlags{"Box": ty.AdtIsBox, "ManuallyDrop": ty.AdtIsManuallyDrop,
		"PhantomData": ty.AdtIsPhantomData, "UnsafeCell": ty.AdtIsUnsafeCell}[name]; ok {
		flags = lang
	}
	a := ty.NewAdtDef(did, kind, defs, ty.ReprOptions{}, flags)
	w.adts[did] = a
	self := ty.NewAdt(a, ty.NewArgsFromTys(tys...))
	w.typeOf[did] = self
	for i := range defs {
		if defs[i].HasCtor {
			c := defs[i].CtorDef
			w.generics[c] = ty.NewGenerics(did, len(tys), nil, false)
			if defs[i].CtorKind == base.CtorFn {
				var in []*ty.Ty
				for _, f := range defs[i].Fields {
					in = append(in, w.typeOf[f.Did])
				}
				w.sigs[c] = ty.NewFnSig(in, self, false, ty.Safe, ty.AbiRust)
				w.typeOf[c] = ty.NewFnDef(c, ty.NewArgsFromTys(tys...))
			} else {
				w.typeOf[c] = self
			}
		}
	}
	return a
}

// structDef declares `struct name<params> { fields }`.
func (w *world) structDef(name string, params []string, fields ...field) *ty.AdtDef {
	return w.adt(name, ty.AdtStruct, params, variantSpec{name: name, brace: true, fields: fields})
}

// unitStruct declares `struct name<params>;`.
func (w *world) unitStruct(name string, params []string) *ty.AdtDef {
	return w.adt(name, ty.AdtStruct, params, variantSpec{name: name})
}

// tupleStruct declares `struct name<params>(tys...);`.
func (w *world) tupleStruct(name string, params []string, tys ...string) *ty.AdtDef {
	var fs []field
	for _, t := range tys {
		fs = append(fs, field{ty: t})
	}
	return w.adt(name, ty.AdtStruct, params, variantSpec{name: name, fields: fs})
}

// enumDef declares an enum.
func (w *world) enumDef(name string, params []string, vs ...variantSpec) *ty.AdtDef {
	return w.adt(name, ty.AdtEnum, params, vs...)
}

// tupleVariant returns a tuple variant spec.
func tupleVariant(name string, tys ...string) variantSpec {
	v := variantSpec{name: name}
	for _, t := range tys {
		v.fields = append(v.fields, field{ty: t})
	}
	return v
}

// fn declares a free fn `name<params>(inputs) -> output` with ABI abi.
func (w *world) fnAbi(name string, abi ty.Abi, params []string, output string, inputs ...string) base.DefId {
	d := w.def(w.root, ty.DPValueNs, name, base.DefFn)
	tys := w.setGenerics(d, base.NoDef, params...)
	var in []*ty.Ty
	for _, s := range inputs {
		in = append(in, w.ty(s))
	}
	w.sigs[d] = ty.NewFnSig(in, w.ty(output), false, ty.Safe, abi)
	w.typeOf[d] = ty.NewFnDef(d, ty.NewArgsFromTys(tys...))
	return d
}

// fn declares a Rust-ABI free fn.
func (w *world) fn(name string, params []string, output string, inputs ...string) base.DefId {
	return w.fnAbi(name, ty.AbiRust, params, output, inputs...)
}

// constItem declares `const name: t`.
func (w *world) constItem(name, t string) base.DefId {
	d := w.def(w.root, ty.DPValueNs, name, base.DefConst)
	w.params = map[string]*ty.Ty{}
	w.typeOf[d] = w.ty(t)
	return d
}

// trait declares `trait name<params>` (with an implicit Self) and its
// methods: each method spec is "name(inputs) -> output" in terms of Self
// and the parameters; the first input of a method with self is `self`.
func (w *world) trait(name string, params []string, methods ...string) base.DefId {
	d := w.def(w.root, ty.DPTypeNs, name, base.DefTrait)
	w.setGenerics(d, base.NoDef, append([]string{"Self"}, params...)...)
	g := w.generics[d]
	g.HasSelf = true
	for _, m := range methods {
		mname, rest, _ := strings.Cut(m, "(")
		ins, out, _ := strings.Cut(rest, ") -> ")
		md := w.def(d, ty.DPValueNs, mname, base.DefAssocFn)
		w.names[name+"::"+mname] = md
		w.setGenerics(md, d)
		var in []*ty.Ty
		hasSelf := false
		for i, s := range splitTopLevel(ins) {
			if i == 0 && strings.Contains(s, "Self") {
				hasSelf = true
			}
			in = append(in, w.ty(s))
		}
		w.sigs[md] = ty.NewFnSig(in, w.ty(out), false, ty.Safe, ty.AbiRust)
		w.typeOf[md] = ty.NewFnDef(md, w.tcx.IdentityArgs(md))
		w.assoc[md] = &ty.AssocItem{Def: md, Kind: ty.AssocFn, Name: mname, HasSelf: hasSelf, Container: ty.ContainerTrait, TraitItem: base.NoDef}
		w.assocIDs[d] = append(w.assocIDs[d], md)
	}
	w.params = map[string]*ty.Ty{}
	return d
}

// dropImpl gives ADT adt a `Drop` impl and returns the impl's drop
// method.
func (w *world) dropImpl(adt string) base.DefId {
	a := w.adts[w.lookup(adt)]
	impl := w.tcx.CreateDef(w.root, ty.DefPathData{Kind: ty.DPImpl}, middle.DefData{Kind: base.DefImpl, ImplOfTrait: true})
	m := w.tcx.CreateDef(impl, ty.DefPathData{Kind: ty.DPValueNs, Name: "drop"}, middle.DefData{Kind: base.DefAssocFn})
	n := w.tcx.GenericsOf(a.Did).Count()
	w.generics[impl] = w.tcx.GenericsOf(a.Did)
	w.generics[m] = ty.NewGenerics(impl, n, nil, false)
	self := w.typeOf[a.Did]
	w.sigs[m] = ty.NewFnSig([]*ty.Ty{ty.NewMutRef(self)}, ty.Types.Unit, false, ty.Safe, ty.AbiRust)
	w.typeOf[m] = ty.NewFnDef(m, w.tcx.IdentityArgs(m))
	traitDrop := w.lookup("Drop::drop")
	w.assoc[m] = &ty.AssocItem{Def: m, Kind: ty.AssocFn, Name: "drop", HasSelf: true, Container: ty.ContainerTraitImpl, TraitItem: traitDrop}
	w.dtors[a.Did] = &ty.Destructor{Did: m}
	return m
}

// setLang records def as lang item name.
func (w *world) setLang(name string, def base.DefId) {
	l, ok := middle.LangItemFromName(name)
	if !ok {
		w.t.Fatalf("world: no lang item %q", name)
	}
	w.lang.Set(l, def)
}

// prelude declares the lang items and core items the passes rely on.
// Tests add further items with the methods above.
func (w *world) prelude() {
	w.setLang("drop", w.trait("Drop", nil, "drop(&mut Self) -> ()"))
	w.setLang("drop_glue", w.fn("drop_glue", []string{"T"}, "()", "&mut T"))
	w.fn("drop_in_place", []string{"T"}, "()", "*mut T")
	w.setLang("phantom_data", w.unitStruct("PhantomData", []string{"T"}).Did)
	w.setLang("non_null", w.structDef("NonNull", []string{"T"}, field{"pointer", "*const T"}).Did)
	w.structDef("Unique", []string{"T"}, field{"pointer", "NonNull<T>"}, field{"_marker", "PhantomData<T>"})
	w.copyAdts[w.lookup("NonNull")] = true
	w.copyAdts[w.lookup("PhantomData")] = true
	w.structDef("BoxRaw", []string{"T"}, field{"pointer", "NonNull<T>"}, field{"_marker", "PhantomData<T>"})
	w.unitStruct("Global", nil)
	w.copyAdts[w.lookup("Global")] = true
	w.setLang("owned_box", w.tupleStruct("Box", []string{"T", "A=Global"}, "BoxRaw<T>", "A").Did)
	w.setLang("manually_drop", w.structDef("ManuallyDrop", []string{"T"}, field{"value", "T"}).Did)
	w.setLang("unsafe_cell", w.structDef("UnsafeCell", []string{"T"}, field{"value", "T"}).Did)
	w.notFreeze[w.lookup("UnsafeCell")] = true
	w.setLang("Option", w.enumDef("Option", []string{"T"}, tupleVariant("None"), tupleVariant("Some", "T")).Did)
}

// splitTopLevel splits a comma-separated list at depth zero.
func splitTopLevel(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	var out []string
	depth, start := 0, 0
	for i, c := range s {
		switch c {
		case '<', '(', '[':
			depth++
		case '>', ')', ']':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	return append(out, strings.TrimSpace(s[start:]))
}

func itoa(i int) string {
	if i < 10 {
		return string(rune('0' + i))
	}
	return itoa(i/10) + string(rune('0'+i%10))
}
