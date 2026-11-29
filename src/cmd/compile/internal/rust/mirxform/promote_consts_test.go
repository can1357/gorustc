package mirxform

import (
	"strconv"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// promoteWorld returns a world with the fake queries promotion needs
// beyond the default world: attributes and const stability (for
// `#[rustc_promotable]`), and mir_built / mir_const_qualif of const items
// whose built bodies are given as rustc dumps in testdata/promote.
type promoteWorld struct {
	*world
	attrs map[base.DefId][]*syntax.Attribute
	stab  map[base.DefId]*middle.Stability
	built map[base.DefId]*mir.Body
}

func newPromoteWorld(t *testing.T) *promoteWorld {
	pw := &promoteWorld{
		world: newWorld(t, session.PanicUnwind),
		attrs: map[base.DefId][]*syntax.Attribute{},
		stab:  map[base.DefId]*middle.Stability{},
		built: map[base.DefId]*mir.Body{},
	}
	tcx := pw.tcx
	middle.AttrsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) []*syntax.Attribute { return pw.attrs[d] })
	middle.LookupConstStabilityQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *middle.Stability { return pw.stab[d] })
	middle.MirBuiltQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *mir.Steal[mir.Body] {
		if b := pw.built[d]; b != nil {
			return mir.NewSteal(b)
		}
		base.Bugf("promote world: no mir_built for %v", d)
		return nil
	})
	middle.MirConstQualifQuery.ProvideFor(tcx, mirConstQualifProvider)
	return pw
}

// promotable marks const fn def `#[rustc_promotable]` with a const
// stability.
func (pw *promoteWorld) promotable(def base.DefId) {
	pw.constness[def] = ty.ConstnessConst
	pw.stab[def] = &middle.Stability{Level: middle.Stable, Feature: "x"}
	pw.attrs[def] = []*syntax.Attribute{syntax.MkAttrWord(&syntax.AttrIdGenerator{}, syntax.AttrOuter, "rustc_promotable", base.Span{}, base.Edition2024)}
}

// parseDump parses a rustc dump of one body: the user type annotation
// table is dropped and locals named by debug info are marked as user
// variables (the MIR text parser leaves them boring).
func (pw *promoteWorld) parseDump(src string) *mir.Body {
	var sb strings.Builder
	for _, line := range strings.SplitAfter(src, "\n") {
		if !strings.HasPrefix(line, "|") {
			sb.WriteString(line)
		}
	}
	b := pw.parseMirBody(sb.String())
	for _, v := range b.VarDebugInfo {
		if l, ok := v.Place.AsLocal(); ok && v.Const == nil {
			b.LocalDecls[l].Info.Kind = mir.LocalUser
		}
	}
	return b
}

// check compares b with the MIR dump want (parsed like the inputs).
func (pw *promoteWorld) check(t *testing.T, b *mir.Body, want string) {
	t.Helper()
	got, exp := pw.printMir(b), pw.printMir(pw.parseDump(want))
	if got != exp {
		t.Errorf("MIR mismatch\n--- got\n%s--- want\n%s--- diff\n%s", got, exp, lineDiff(exp, got))
	}
}

// setBuilt records testdata file name as the built MIR of def.
func (pw *promoteWorld) setBuilt(def base.DefId, name string) {
	pw.built[def] = pw.parseDump(readTestdata(pw.t.(*testing.T), "promote/"+name))
}

// checkPromote runs promoteTemps on testdata/promote/<name>.before.mir and
// compares the body with <name>.after.mir and the promoteds with
// <name>.promoted<N>.mir; want is the number of promoteds.
func checkPromote(t *testing.T, pw *promoteWorld, name string, want int) {
	t.Helper()
	b := pw.parseDump(readTestdata(t, "promote/"+name+".before.mir"))
	promoted := promoteTemps(pw.tcx, b)
	pw.check(t, b, readTestdata(t, "promote/"+name+".after.mir"))
	if len(promoted) != want {
		t.Fatalf("%s: got %d promoteds, want %d", name, len(promoted), want)
	}
	for i, p := range promoted {
		if p.Source.Promoted != mir.SomePromoted(mir.Promoted(i)) || p.Phase != mir.PhaseAnalysisInitial {
			t.Errorf("%s: promoted %d has source %v phase %v", name, i, p.Source.Promoted, p.Phase)
		}
		pw.check(t, p, readTestdata(t, "promote/"+name+".promoted"+strconv.Itoa(i)+".mir"))
	}
}

func TestPromoteLiteral(t *testing.T) {
	pw := newPromoteWorld(t)
	pw.fn("lit", nil, "&i32")
	checkPromote(t, pw, "lit.lit", 1)
}

func TestPromoteArray(t *testing.T) {
	pw := newPromoteWorld(t)
	pw.fn("array", nil, "&[i32; 2]")
	checkPromote(t, pw, "array.array", 1)
}

// TestPromoteCheckedAdd: the overflow-checked add is promoted; the tuple
// temp is used twice (assert and field move), so it is kept in the source
// and copied into the promoted.
func TestPromoteCheckedAdd(t *testing.T) {
	pw := newPromoteWorld(t)
	pw.fn("add", nil, "&i32")
	checkPromote(t, pw, "add.add", 1)
}

// TestPromoteIndex: the array of `&[1, 2, 3][1]` is promoted, the index
// stays in the source. rustc keeps the array assignment in the source
// because the borrowck-only `FakeRead(ForIndex, _2)` counts as a second
// use; this MIR has no FakeRead, so the array temp is moved out (the
// expected .after.mir drops `_2`'s assignment and storage markers).
func TestPromoteIndex(t *testing.T) {
	pw := newPromoteWorld(t)
	pw.fn("index", nil, "&i32")
	checkPromote(t, pw, "index.index", 1)
}

// TestPromoteDivision: division by a non-zero constant is promoted, a
// division of an argument is not.
func TestPromoteDivision(t *testing.T) {
	pw := newPromoteWorld(t)
	pw.fn("div", nil, "&i32")
	pw.fn("div_arg", nil, "i32", "i32")
	checkPromote(t, pw, "div.div", 1)
	checkPromote(t, pw, "div.div_arg", 0)
}

// TestPromoteConstItem: `&C.b` and `&C` promote the const item read; the
// qualifs come from mir_const_qualif of C's built body.
func TestPromoteConstItem(t *testing.T) {
	pw := newPromoteWorld(t)
	pw.structDef("P", nil, field{"a", "i32"}, field{"b", "i32"})
	pw.setBuilt(pw.constItem("C", "P"), "const_field.C.before.mir")
	pw.fn("field", nil, "&i32")
	pw.fn("whole", nil, "&P")
	checkPromote(t, pw, "const_field.field", 1)
	checkPromote(t, pw, "const_field.whole", 1)
}

// TestPromoteNoneString: `&None::<String>` is promoted although String
// needs drop: NeedsDrop is value-based and the None aggregate has no
// operands.
func TestPromoteNoneString(t *testing.T) {
	pw := newPromoteWorld(t)
	pw.tupleStruct("String", nil, "i32")
	pw.dropImpl("String")
	pw.fn("none", nil, "&Option<String>")
	checkPromote(t, pw, "none_string.none", 1)
}

// TestPromoteInteriorMutability: a const of type Cell<i32> has
// HasMutInterior (from mir_const_qualif: its value comes from a call) and
// a shared borrow of it is not promoted.
func TestPromoteInteriorMutability(t *testing.T) {
	pw := newPromoteWorld(t)
	pw.structDef("Cell", []string{"T"}, field{"value", "UnsafeCell<T>"})
	pw.fn("Cell::new", []string{"T"}, "Cell<T>", "T")
	pw.fn("Cell::get", []string{"T"}, "T", "&Cell<T>")
	pw.setBuilt(pw.constItem("C", "Cell<i32>"), "interior_mut.C.before.mir")
	pw.fn("cell", nil, "i32")
	checkPromote(t, pw, "interior_mut.cell", 0)
}

// TestPromoteDropType: a value of a type with a Drop impl is not promoted.
func TestPromoteDropType(t *testing.T) {
	pw := newPromoteWorld(t)
	pw.tupleStruct("D", nil, "i32")
	pw.dropImpl("D")
	pw.fn("dropped", nil, "i32")
	checkPromote(t, pw, "drop_type.dropped", 0)
}

// TestPromoteMutEmptyArray: `&mut []` is promoted, `&mut [1]` is not.
func TestPromoteMutEmptyArray(t *testing.T) {
	pw := newPromoteWorld(t)
	pw.fn("empty", nil, "&mut [i32; 0]")
	pw.fn("nonempty", nil, "i32")
	checkPromote(t, pw, "mut_empty.empty", 1)
	checkPromote(t, pw, "mut_empty.nonempty", 0)
}

// TestPromoteConstFnCall: a const fn call is promoted in a const item (in
// a block that is not dead code) but not in a fn.
func TestPromoteConstFnCall(t *testing.T) {
	pw := newPromoteWorld(t)
	f := pw.fn("f", nil, "i32")
	pw.constness[f] = ty.ConstnessConst
	pw.constItem("X", "&i32")
	pw.fn("g", nil, "i32")
	checkPromote(t, pw, "const_call.X", 1)
	checkPromote(t, pw, "const_call.g", 0)
}

// TestPromoteRustcPromotable: a `#[rustc_promotable]` const fn call is
// promoted in a fn.
func TestPromoteRustcPromotable(t *testing.T) {
	pw := newPromoteWorld(t)
	pw.promotable(pw.fn("p", nil, "i32"))
	pw.fn("g", nil, "&i32")
	checkPromote(t, pw, "promotable.g", 1)
}

// TestPromoteRequiredConsts: promoting a call adds the promoted to the
// source's required consts.
func TestPromoteRequiredConsts(t *testing.T) {
	pw := newPromoteWorld(t)
	pw.promotable(pw.fn("p", nil, "i32"))
	pw.fn("g", nil, "&i32")
	b := pw.parseDump(readTestdata(t, "promote/promotable.g.before.mir"))
	promoteTemps(pw.tcx, b)
	if len(b.RequiredConsts) != 1 || b.RequiredConsts[0].Const.Uneval.Promoted != mir.SomePromoted(0) {
		t.Errorf("required consts: %+v", b.RequiredConsts)
	}
}

// TestMirConstQualif checks mir_const_qualif on const bodies.
func TestMirConstQualif(t *testing.T) {
	pw := newPromoteWorld(t)
	pw.structDef("Cell", []string{"T"}, field{"value", "UnsafeCell<T>"})
	pw.fn("Cell::new", []string{"T"}, "Cell<T>", "T")
	pw.structDef("P", nil, field{"a", "i32"}, field{"b", "i32"})
	pw.tupleStruct("String", nil, "i32")
	pw.dropImpl("String")
	pw.fn("mk", nil, "String")

	cell := pw.constItem("CELL", "Cell<i32>")
	pw.built[cell] = pw.parseDump(strings.ReplaceAll(readTestdata(t, "promote/interior_mut.C.before.mir"), "const C:", "const CELL:"))
	p := pw.constItem("PP", "P")
	pw.built[p] = pw.parseDump(strings.ReplaceAll(readTestdata(t, "promote/const_field.C.before.mir"), "const C:", "const PP:"))
	none := pw.constItem("NONE", "Option<String>")
	pw.built[none] = pw.parseDump(`const NONE: Option<String> = {
    let mut _0: std::option::Option<std::string::String>;

    bb0: {
        _0 = Option::<String>::None;
        return;
    }
}`)
	some := pw.constItem("SOME", "Option<String>")
	pw.built[some] = pw.parseDump(`const SOME: Option<String> = {
    let mut _0: std::option::Option<std::string::String>;
    let mut _1: std::string::String;

    bb0: {
        StorageLive(_1);
        _1 = mk() -> [return: bb1, unwind: bb2];
    }

    bb1: {
        _0 = Option::<String>::Some(move _1);
        StorageDead(_1);
        return;
    }

    bb2 (cleanup): {
        resume;
    }
}`)
	moved := pw.constItem("MOVED", "Option<String>")
	pw.built[moved] = pw.parseDump(`const MOVED: Option<String> = {
    let mut _0: std::option::Option<std::string::String>;
    let mut _1: std::option::Option<std::string::String>;

    bb0: {
        _1 = Option::<String>::None;
        _0 = move _1;
        return;
    }
}`)
	diverge := pw.constItem("DIVERGE", "String")
	pw.built[diverge] = pw.parseDump(`const DIVERGE: String = {
    let mut _0: std::string::String;

    bb0: {
        unreachable;
    }
}`)

	for _, tc := range []struct {
		def  base.DefId
		want mir.ConstQualifs
	}{
		{cell, mir.ConstQualifs{HasMutInterior: true}},
		{p, mir.ConstQualifs{}},
		{none, mir.ConstQualifs{}},
		{some, mir.ConstQualifs{NeedsDrop: true, NeedsNonConstDrop: true}},
		{moved, mir.ConstQualifs{}},
		{diverge, mir.ConstQualifs{NeedsDrop: true, NeedsNonConstDrop: true}},
	} {
		if got := pw.tcx.MirConstQualif(tc.def); got != tc.want {
			t.Errorf("%s: got %+v, want %+v", pw.tcx.DefPathStr(tc.def), got, tc.want)
		}
	}
}
