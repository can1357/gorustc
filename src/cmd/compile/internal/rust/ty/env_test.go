package ty

import (
	"strings"

	"cmd/compile/internal/rust/base"
)

// mockEnv is a hand-built definition table implementing PrintEnv for tests.
type mockEnv struct {
	crateNames []string
	local      base.CrateNum
	visible    map[base.DefId]VisibleParent
	trimmed    map[base.DefId]string
	langNames  map[base.DefId]string
	spans      []string // DefSpan(def).Lo-1 indexes this
	snippets   map[base.DefId]string
	spanFn     func(base.Span) string
	defs       map[base.DefId]*mockDef
	next       map[base.CrateNum]base.DefIndex
	disamb     map[disKey]uint32
	fnTraits   map[base.DefId]ClosureKind
	autos      map[base.DefId]bool
	asyncFn    map[base.DefId]ClosureKind
}

type disKey struct {
	parent base.DefId
	data   DefPathData
}

type mockDef struct {
	key          DefKey
	kind         base.DefKind
	span         base.Span
	itemBounds   []SpannedPredicate
	coroutineFor base.DefId
	generics     *Generics
	typeOf       *Ty
	constDefault *Const
	implTrait    *TraitRef
	fnSig        *FnSig
	traitDef     *TraitDef
	coroutine    CoroutineKind
	superPreds   []SpannedPredicate
	adt          *AdtDef
	predicates   *GenericPredicates
}

var emptyGenerics = NewGenerics(base.NoDef, 0, nil, false)

func newMockEnv() *mockEnv {
	return &mockEnv{
		defs:      map[base.DefId]*mockDef{},
		next:      map[base.CrateNum]base.DefIndex{},
		disamb:    map[disKey]uint32{},
		fnTraits:  map[base.DefId]ClosureKind{},
		autos:     map[base.DefId]bool{},
		asyncFn:   map[base.DefId]ClosureKind{},
		visible:   map[base.DefId]VisibleParent{},
		trimmed:   map[base.DefId]string{},
		langNames: map[base.DefId]string{},
		snippets:  map[base.DefId]string{},
		local:     ^base.CrateNum(0),
	}
}

func (e *mockEnv) md(d base.DefId) *mockDef {
	m := e.defs[d]
	if m == nil {
		panic("mockEnv: unknown def " + d.String())
	}
	return m
}

func (e *mockEnv) GenericsOf(d base.DefId) *Generics {
	if g := e.md(d).generics; g != nil {
		return g
	}
	return emptyGenerics
}
func (e *mockEnv) TypeOf(d base.DefId) *Ty {
	if t := e.md(d).typeOf; t != nil {
		return t
	}
	panic("mockEnv: no type_of for " + d.String())
}
func (e *mockEnv) ConstParamDefault(d base.DefId) *Const { return e.md(d).constDefault }
func (e *mockEnv) Parent(d base.DefId) base.DefId {
	return base.DefId{Krate: d.Krate, Index: e.md(d).key.Parent}
}
func (e *mockEnv) DefKey(d base.DefId) DefKey               { return e.md(d).key }
func (e *mockEnv) CrateName(c base.CrateNum) string         { return e.crateNames[c] }
func (e *mockEnv) FnSig(d base.DefId) *FnSig                { return e.md(d).fnSig }
func (e *mockEnv) CoroutineKind(d base.DefId) CoroutineKind { return e.md(d).coroutine }
func (e *mockEnv) ExplicitSuperPredicatesOf(d base.DefId) []SpannedPredicate {
	return e.md(d).superPreds
}
func (e *mockEnv) ImplTraitRef(d base.DefId) (TraitRef, bool) {
	if t := e.md(d).implTrait; t != nil {
		return *t, true
	}
	return TraitRef{}, false
}
func (e *mockEnv) TraitDef(d base.DefId) *TraitDef {
	if t := e.md(d).traitDef; t != nil {
		return t
	}
	return &TraitDef{Def: d}
}
func (e *mockEnv) FnTraitKind(d base.DefId) (ClosureKind, bool) {
	k, ok := e.fnTraits[d]
	return k, ok
}
func (e *mockEnv) TraitIsAuto(d base.DefId) bool     { return e.autos[d] }
func (e *mockEnv) DefKind(d base.DefId) base.DefKind { return e.md(d).kind }
func (e *mockEnv) LocalCrate() base.CrateNum         { return e.local }
func (e *mockEnv) VisibleParent(local base.CrateNum, d base.DefId) (VisibleParent, bool) {
	if local != e.local {
		panic("mockEnv: VisibleParent for another crate")
	}
	vp, ok := e.visible[d]
	return vp, ok
}
func (e *mockEnv) TrimmedDefPath(local base.CrateNum, d base.DefId) (string, bool) {
	n, ok := e.trimmed[d]
	return n, ok
}
func (e *mockEnv) SafeTargetFeatures(base.DefId) bool { return false }
func (e *mockEnv) CoroutineForClosure(d base.DefId) base.DefId {
	return e.md(d).coroutineFor
}
func (e *mockEnv) AsyncFnTraitKind(d base.DefId) (ClosureKind, bool) {
	k, ok := e.asyncFn[d]
	return k, ok
}
func (e *mockEnv) FnTraitDef(kind ClosureKind, async bool) (base.DefId, bool) {
	m := e.fnTraits
	if async {
		m = e.asyncFn
	}
	for d, k := range m {
		if k == kind {
			return d, true
		}
	}
	return base.NoDef, false
}
func (e *mockEnv) LangItemName(d base.DefId) (string, bool) {
	n, ok := e.langNames[d]
	return n, ok
}
func (e *mockEnv) ExplicitItemBounds(d base.DefId) []SpannedPredicate { return e.md(d).itemBounds }
func (e *mockEnv) DefSpan(d base.DefId) base.Span                     { return e.md(d).span }
func (e *mockEnv) SpanString(sp base.Span) string {
	if e.spanFn != nil {
		return e.spanFn(sp)
	}
	if sp.Lo == 0 {
		return "no-location"
	}
	return e.spans[sp.Lo-1]
}
func (e *mockEnv) SpanSnippet(sp base.Span) (string, bool) { return "", false }

// setSpan gives d a span that SpanString renders as s.
func (e *mockEnv) setSpan(d base.DefId, s string) {
	e.spans = append(e.spans, s)
	e.md(d).span = base.Span{Lo: base.Pos(len(e.spans)), Hi: base.Pos(len(e.spans))}
}
func (e *mockEnv) PredicatesOf(d base.DefId) *GenericPredicates {
	if p := e.md(d).predicates; p != nil {
		return p
	}
	return &GenericPredicates{Parent: base.NoDef}
}

func (e *mockEnv) crate(name string) base.DefId {
	for i, n := range e.crateNames {
		if n == name {
			return base.DefId{Krate: base.CrateNum(i), Index: 0}
		}
	}
	c := base.CrateNum(len(e.crateNames))
	e.crateNames = append(e.crateNames, name)
	d := base.DefId{Krate: c, Index: 0}
	e.defs[d] = &mockDef{kind: base.DefMod, key: DefKey{Parent: base.InvalidDefIndex, Data: DisambiguatedDefPathData{Data: DefPathData{Kind: DPCrateRoot}}}}
	e.next[c] = 1
	return d
}

func (e *mockEnv) child(parent base.DefId, kind DefPathDataKind, name string) base.DefId {
	data := DefPathData{Kind: kind, Name: name}
	k := disKey{parent, data}
	dis := e.disamb[k]
	e.disamb[k] = dis + 1
	d := base.DefId{Krate: parent.Krate, Index: e.next[parent.Krate]}
	e.next[parent.Krate]++
	e.defs[d] = &mockDef{kind: defaultKind[kind], key: DefKey{Parent: parent.Index, Data: DisambiguatedDefPathData{Data: data, Disambiguator: dis}}}
	return d
}

// lookup finds an existing named child.
func (e *mockEnv) lookup(parent base.DefId, name string) (base.DefId, bool) {
	for d, m := range e.defs {
		if d.Krate == parent.Krate && m.key.Parent == parent.Index && m.key.Data.Data.Name == name &&
			m.key.Data.Data.Kind != DPCrateRoot {
			return d, true
		}
	}
	return base.NoDef, false
}

// path returns the def `crate::a::b::last`, creating TypeNs components as
// needed; the last component gets kind last.
func (e *mockEnv) path(p string, last DefPathDataKind) base.DefId {
	segs := strings.Split(p, "::")
	d := e.crate(segs[0])
	for i, s := range segs[1:] {
		if x, ok := e.lookup(d, s); ok {
			d = x
			continue
		}
		k := DPTypeNs
		if i == len(segs)-2 {
			k = last
		}
		d = e.child(d, k, s)
		if i < len(segs)-2 {
			e.md(d).kind = base.DefMod
		}
	}
	return d
}

type pspec struct {
	name      string
	isConst   bool
	tyDefault *Ty
	ctDefault *Const
	synthetic bool
}

func tp(name string) pspec           { return pspec{name: name} }
func tpd(name string, def *Ty) pspec { return pspec{name: name, tyDefault: def} }
func cp(name string) pspec           { return pspec{name: name, isConst: true} }

// setGenerics gives item own params under parent (NoDef for none).
func (e *mockEnv) setGenerics(item, parent base.DefId, hasSelf bool, ps ...pspec) *Generics {
	pc := 0
	if parent.IsValid() {
		pc = e.GenericsOf(parent).Count()
		hasSelf = hasSelf || e.GenericsOf(parent).HasSelf
	}
	var own []GenericParamDef
	for i, p := range ps {
		pd := e.child(item, DPTypeNs, p.name)
		k := TypeParamKind
		if p.isConst {
			k = ConstParamKind
		}
		gp := GenericParamDef{Name: p.name, Def: pd, Index: uint32(pc + i), Kind: k, Synthetic: p.synthetic}
		if p.tyDefault != nil {
			gp.HasDefault = true
			e.md(pd).typeOf = p.tyDefault
		}
		if p.ctDefault != nil {
			gp.HasDefault = true
			e.md(pd).constDefault = p.ctDefault
		}
		own = append(own, gp)
	}
	g := NewGenerics(parent, pc, own, hasSelf)
	e.md(item).generics = g
	return g
}

// trait declares a trait with Self and the given params.
func (e *mockEnv) trait(p string, ps ...pspec) base.DefId {
	d := e.path(p, DPTypeNs)
	e.md(d).kind = base.DefTrait
	e.setGenerics(d, base.NoDef, true, append([]pspec{tp("Self")}, ps...)...)
	return d
}

// assocTy declares an associated type of a trait.
func (e *mockEnv) assocTy(trait base.DefId, name string) base.DefId {
	d := e.child(trait, DPTypeNs, name)
	e.md(d).kind = base.DefAssocTy
	e.setGenerics(d, trait, true)
	return d
}

// adt declares a struct (one variant with the given fields) or enum.
func (e *mockEnv) adt(p string, kind AdtKind, ps ...pspec) base.DefId {
	return e.adtDecl(e.path(p, DPTypeNs), kind, ps...)
}

// adtIn declares an ADT named name under parent.
func (e *mockEnv) adtIn(parent base.DefId, name string, kind AdtKind, ps ...pspec) base.DefId {
	return e.adtDecl(e.child(parent, DPTypeNs, name), kind, ps...)
}

func (e *mockEnv) adtDecl(d base.DefId, kind AdtKind, ps ...pspec) base.DefId {
	e.md(d).kind = [...]base.DefKind{base.DefStruct, base.DefUnion, base.DefEnum}[kind]
	e.setGenerics(d, base.NoDef, false, ps...)
	var vs []VariantDef
	if kind != AdtEnum {
		vs = []VariantDef{{Def: d, Name: e.md(d).key.Data.Data.Name}}
	}
	e.md(d).adt = NewAdtDef(d, kind, vs, ReprOptions{}, 0)
	return d
}

func (e *mockEnv) adtDef(d base.DefId) *AdtDef { return e.md(d).adt }

// ty returns the ADT type d<args>.
func (e *mockEnv) ty(d base.DefId, args ...GenericArg) *Ty {
	return NewAdt(e.adtDef(d), NewArgs(args...))
}

// variant adds a variant to enum d.
func (e *mockEnv) variant(d base.DefId, name string, ctor base.CtorKind, hasCtor bool, fields ...string) base.DefId {
	v := e.child(d, DPTypeNs, name)
	e.md(v).kind = base.DefVariant
	e.setGenerics(v, d, false)
	vd := VariantDef{Def: v, Name: name, HasCtor: hasCtor, CtorKind: ctor, Discr: VariantDiscr{Kind: DiscrRelative, Offset: uint32(len(e.adtDef(d).Variants))}}
	if hasCtor {
		vd.CtorDef = e.child(v, DPCtor, "")
		e.setGenerics(vd.CtorDef, d, false)
	}
	for _, f := range fields {
		vd.Fields = append(vd.Fields, FieldDef{Did: e.child(v, DPValueNs, f), Name: f})
	}
	a := e.adtDef(d)
	a.Variants = append(a.Variants, vd)
	return v
}

var defaultKind = map[DefPathDataKind]base.DefKind{
	DPImpl: base.DefImpl, DPTypeNs: base.DefStruct, DPValueNs: base.DefFn, DPClosure: base.DefClosure,
	DPCtor: base.DefCtor, DPAnonConst: base.DefAnonConst, DPOpaqueTy: base.DefOpaqueTy,
	DPAnonAssocTy: base.DefAssocTy, DPForeignMod: base.DefForeignMod, DPUse: base.DefUse,
}
