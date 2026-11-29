package mirutil

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// testEnv is a hand-built compilation: a definition table with fake
// providers for the queries the tests need.
type testEnv struct {
	t        *testing.T
	tcx      *middle.Ctxt
	roots    map[string]base.DefId
	generics map[base.DefId]*ty.Generics
	typeOf   map[base.DefId]*ty.Ty
	adts     map[base.DefId]*ty.AdtDef
	byName   map[string]base.DefId
	visible  middle.VisibleParentMap
	trimmed  middle.TrimmedDefPaths
}

var noGenerics = ty.NewGenerics(base.NoDef, 0, nil, false)

func newTestEnv(t *testing.T) *testEnv {
	g := &session.Graph{}
	names := []string{"a", "core", "std"}
	for i, n := range names {
		g.Crates = append(g.Crates, &session.Crate{Num: base.CrateNum(i), Name: n, OverflowChecks: true})
	}
	e := &testEnv{
		t:        t,
		tcx:      middle.New(&session.Session{Graph: g, Sources: base.NewSourceMap()}),
		roots:    map[string]base.DefId{},
		generics: map[base.DefId]*ty.Generics{},
		typeOf:   map[base.DefId]*ty.Ty{},
		adts:     map[base.DefId]*ty.AdtDef{},
		byName:   map[string]base.DefId{},
		visible:  middle.VisibleParentMap{},
		trimmed:  middle.TrimmedDefPaths{},
	}
	for i, n := range names {
		e.roots[n] = e.tcx.CreateCrateRoot(base.CrateNum(i), base.Span{})
	}
	middle.GenericsOfQuery.ProvideFor(e.tcx, func(_ *middle.Ctxt, d base.DefId) *ty.Generics {
		if g := e.generics[d]; g != nil {
			return g
		}
		return noGenerics
	})
	middle.TypeOfQuery.ProvideFor(e.tcx, func(_ *middle.Ctxt, d base.DefId) *ty.Ty {
		if t := e.typeOf[d]; t != nil {
			return t
		}
		base.Bugf("test: no type_of for %v", d)
		return nil
	})
	middle.AdtDefQuery.ProvideFor(e.tcx, func(_ *middle.Ctxt, d base.DefId) *ty.AdtDef {
		if a := e.adts[d]; a != nil {
			return a
		}
		base.Bugf("test: no adt_def for %v", d)
		return nil
	})
	middle.VisibleParentMapQuery.ProvideFor(e.tcx, func(*middle.Ctxt, base.CrateNum) middle.VisibleParentMap { return e.visible })
	middle.TrimmedDefPathsQuery.ProvideFor(e.tcx, func(*middle.Ctxt, base.CrateNum) middle.TrimmedDefPaths { return e.trimmed })
	return e
}

// reexport makes def visible as `parent::name` (a std-style re-export)
// and, if trim, printable as just its name in trimmed paths.
func (e *testEnv) reexport(def, parent base.DefId, name string, trim bool) {
	e.visible[def] = ty.VisibleParent{Parent: parent, Name: name}
	if trim {
		e.trimmed[def] = name
	}
}

// def creates a definition under parent and records it by name (the last
// definition with a name wins).
func (e *testEnv) def(parent base.DefId, kind ty.DefPathDataKind, name string, dk base.DefKind) base.DefId {
	d := e.tcx.CreateDef(parent, ty.DefPathData{Kind: kind, Name: name}, middle.DefData{Kind: dk})
	e.byName[name] = d
	return d
}

func (e *testEnv) fnDef(parent base.DefId, name string) base.DefId {
	return e.def(parent, ty.DPValueNs, name, base.DefFn)
}

// typeParams gives item own type parameters and returns their types.
func (e *testEnv) typeParams(item base.DefId, names ...string) []*ty.Ty {
	var own []ty.GenericParamDef
	var tys []*ty.Ty
	for i, n := range names {
		p := e.def(item, ty.DPTypeNs, n, base.DefTyParam)
		own = append(own, ty.GenericParamDef{Name: n, Def: p, Index: uint32(i), Kind: ty.TypeParamKind})
		tys = append(tys, ty.NewParam(uint32(i), n))
	}
	e.generics[item] = ty.NewGenerics(base.NoDef, 0, own, false)
	return tys
}

// variant describes a variant for adt: a name, a constructor kind (hasCtor
// false for brace variants) and field names/types.
type variant struct {
	name    string
	hasCtor bool
	ctor    base.CtorKind
	fields  []string
	tys     []*ty.Ty
}

// adt defines a struct (one variant named like the ADT) or enum.
func (e *testEnv) adt(parent base.DefId, name string, kind ty.AdtKind, vs ...variant) *ty.AdtDef {
	dk := base.DefStruct
	if kind == ty.AdtEnum {
		dk = base.DefEnum
	}
	did := e.def(parent, ty.DPTypeNs, name, dk)
	var defs []ty.VariantDef
	for vi, v := range vs {
		vdid := did
		if kind == ty.AdtEnum {
			vdid = e.def(did, ty.DPTypeNs, v.name, base.DefVariant)
		}
		vd := ty.VariantDef{Def: vdid, Name: v.name, HasCtor: v.hasCtor, CtorKind: v.ctor,
			Discr: ty.VariantDiscr{Kind: ty.DiscrRelative, Offset: uint32(vi)}}
		if v.hasCtor {
			vd.CtorDef = e.tcx.CreateDef(vdid, ty.DefPathData{Kind: ty.DPCtor}, middle.DefData{Kind: base.DefCtor, CtorKind: v.ctor})
		}
		for i, f := range v.fields {
			fd := e.def(vdid, ty.DPValueNs, f, base.DefField)
			e.typeOf[fd] = v.tys[i]
			vd.Fields = append(vd.Fields, ty.FieldDef{Did: fd, Name: f})
		}
		defs = append(defs, vd)
	}
	a := ty.NewAdtDef(did, kind, defs, ty.ReprOptions{}, 0)
	e.adts[did] = a
	return a
}
