package dataflow

import (
	"slices"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// testEnv is a hand-built compilation with fake providers for the
// queries dataflow uses (adt_destructor).
type testEnv struct {
	t     *testing.T
	tcx   *middle.Ctxt
	root  base.DefId
	dtors map[base.DefId]bool
	box   *ty.AdtDef
}

// sharedEnv is shared by all tests: interned ADT types are keyed by DefId,
// so two compilations allocating the same DefIds would collide.
var sharedEnv *testEnv

func newTestEnv(t *testing.T) *testEnv {
	if sharedEnv == nil {
		sharedEnv = makeTestEnv()
	}
	sharedEnv.t = t
	return sharedEnv
}

func makeTestEnv() *testEnv {
	g := &session.Graph{Crates: []*session.Crate{{Num: 0, Name: "a"}}}
	e := &testEnv{
		tcx:   middle.New(&session.Session{Graph: g, Sources: base.NewSourceMap()}),
		dtors: map[base.DefId]bool{},
	}
	e.root = e.tcx.CreateCrateRoot(0, base.Span{})
	middle.AdtDestructorQuery.ProvideFor(e.tcx, func(_ *middle.Ctxt, d base.DefId) *ty.Destructor {
		if e.dtors[d] {
			return &ty.Destructor{Did: d}
		}
		return nil
	})
	e.box = e.adt("Box", ty.AdtStruct, ty.AdtIsBox, fieldsV("Box", "ptr"))
	return e
}

type variantSpec struct {
	name   string
	fields []string
}

func fieldsV(name string, fields ...string) variantSpec { return variantSpec{name, fields} }

// adt defines a struct (one variant), union or enum with the given flags.
func (e *testEnv) adt(name string, kind ty.AdtKind, flags ty.AdtFlags, vs ...variantSpec) *ty.AdtDef {
	dk := map[ty.AdtKind]base.DefKind{ty.AdtStruct: base.DefStruct, ty.AdtEnum: base.DefEnum, ty.AdtUnion: base.DefUnion}[kind]
	did := e.tcx.CreateDef(e.root, ty.DefPathData{Kind: ty.DPTypeNs, Name: name}, middle.DefData{Kind: dk})
	var defs []ty.VariantDef
	for i, v := range vs {
		vdid := did
		if kind == ty.AdtEnum {
			vdid = e.tcx.CreateDef(did, ty.DefPathData{Kind: ty.DPTypeNs, Name: v.name}, middle.DefData{Kind: base.DefVariant})
		}
		vd := ty.VariantDef{Def: vdid, Name: v.name, Discr: ty.VariantDiscr{Kind: ty.DiscrRelative, Offset: uint32(i)}}
		for _, f := range v.fields {
			fd := e.tcx.CreateDef(vdid, ty.DefPathData{Kind: ty.DPValueNs, Name: f}, middle.DefData{Kind: base.DefField})
			vd.Fields = append(vd.Fields, ty.FieldDef{Did: fd, Name: f})
		}
		defs = append(defs, vd)
	}
	return ty.NewAdtDef(did, kind, defs, ty.ReprOptions{}, flags)
}

func (e *testEnv) boxOf(t *ty.Ty) *ty.Ty { return ty.NewAdt(e.box, ty.NewArgsFromTys(t)) }

// droppy is the move-path filter of the tests: ADTs, and tuples and
// arrays containing them (a stand-in for needs_drop).
func droppy(t *ty.Ty) bool {
	switch t.Kind() {
	case ty.Adt:
		return true
	case ty.Tuple:
		return slices.ContainsFunc(t.TupleFields().Slice(), droppy)
	case ty.Array:
		return droppy(t.Elem())
	}
	return false
}

// Body building DSL.

var si = mir.SourceInfo{}

func loc(bb mir.BasicBlock, i int) mir.Location { return mir.Location{Block: bb, StatementIndex: i} }

func pl(l mir.Local, elems ...mir.PlaceElem) mir.Place { return mir.NewPlace(l, elems...) }

func fld(i int, t *ty.Ty) mir.PlaceElem { return mir.FieldElem(mir.FieldIdx(i), t) }

func down(v int) mir.PlaceElem { return mir.DowncastElem("", mir.VariantIdx(v)) }

func mv(p mir.Place) mir.Operand { return mir.MoveOf(p) }

func cp(p mir.Place) mir.Operand { return mir.CopyOf(p) }

func unit() mir.Operand { return mir.ZeroSizedConstant(ty.Types.Unit, base.Span{}) }

func assign(p mir.Place, rv mir.Rvalue) mir.Statement { return mir.NewAssign(si, p, rv) }

func use(op mir.Operand) mir.Rvalue { return &mir.Use{Operand: op} }

func storageLive(l mir.Local) mir.Statement { return mir.NewStorageLive(si, l) }

func storageDead(l mir.Local) mir.Statement { return mir.NewStorageDead(si, l) }

func blk(term mir.TerminatorKind, stmts ...mir.Statement) mir.BasicBlockData {
	return mir.BasicBlockData{Statements: stmts, Terminator: &mir.Terminator{Kind: term}}
}

func cleanup(term mir.TerminatorKind, stmts ...mir.Statement) mir.BasicBlockData {
	b := blk(term, stmts...)
	b.IsCleanup = true
	return b
}

func gotoT(bb mir.BasicBlock) *mir.Goto { return &mir.Goto{Target: bb} }

func ret() *mir.Return { return &mir.Return{} }

func resume() *mir.UnwindResume { return &mir.UnwindResume{} }

func switchInt(discr mir.Operand, vals []uint64, targets []mir.BasicBlock, otherwise mir.BasicBlock) *mir.SwitchInt {
	vs := make([]base.Uint128, len(vals))
	for i, v := range vals {
		vs[i] = base.U128From64(v)
	}
	return &mir.SwitchInt{Discr: discr, Targets: mir.NewSwitchTargets(vs, targets, otherwise)}
}

func call(dest mir.Place, target, unwind mir.BasicBlock, args ...mir.Operand) *mir.Call {
	c := &mir.Call{Func: unit(), Destination: dest, Target: target, Unwind: mir.UnwindActionContinue}
	for _, a := range args {
		c.Args = append(c.Args, mir.Spanned[mir.Operand]{Node: a})
	}
	if unwind != mir.NoBlock {
		c.Unwind = mir.UnwindActionCleanup(unwind)
	}
	return c
}

func drop(p mir.Place, target, unwind mir.BasicBlock) *mir.Drop {
	d := &mir.Drop{Place: p, Target: target, Unwind: mir.UnwindActionContinue, Drop: mir.NoBlock}
	if unwind != mir.NoBlock {
		d.Unwind = mir.UnwindActionCleanup(unwind)
	}
	return d
}

// body builds a body with locals of the given types (local 0 first).
func body(argCount int, locals []*ty.Ty, blocks ...mir.BasicBlockData) *mir.Body {
	decls := make([]mir.LocalDecl, len(locals))
	for i, t := range locals {
		decls[i] = mir.NewLocalDecl(t, base.Span{})
	}
	return mir.NewBody(mir.MirSource{}, blocks, []mir.SourceScopeData{{ParentScope: mir.NoSourceScope, InlinedParentScope: mir.NoSourceScope}},
		decls, argCount, nil, base.Span{}, nil)
}

// elems returns the elements of a set as a sorted slice.
func elems[T Idx](seq func(func(T) bool)) []T {
	var out []T
	seq(func(e T) bool { out = append(out, e); return true })
	return out
}

func mps(vs ...MovePathIndex) []MovePathIndex { return append([]MovePathIndex{}, vs...) }

func lcl(vs ...mir.Local) []mir.Local { return vs }

func checkSet[T Idx](t *testing.T, what string, got func(func(T) bool), want []T) {
	t.Helper()
	g := elems(got)
	if !slices.Equal(g, want) {
		t.Errorf("%s = %v, want %v", what, g, want)
	}
}

// checkMaybeInit checks a MaybeInitializedPlaces state; want nil means
// unreachable.
func checkMaybeInit(t *testing.T, what string, s *MaybeInitializedPlacesDomain, want []MovePathIndex) {
	t.Helper()
	set, ok := s.Set()
	if want == nil {
		if ok {
			t.Errorf("%s = %v, want unreachable", what, elems(set.All()))
		}
		return
	}
	if !ok {
		t.Errorf("%s unreachable, want %v", what, want)
		return
	}
	checkSet(t, what, set.All(), want)
}
