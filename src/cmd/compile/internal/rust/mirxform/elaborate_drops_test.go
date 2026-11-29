package mirxform

import (
	"testing"

	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
)

// elabCase is a golden test: testdata/<group>/<name>.{before,after}.mir
// with the items declared by decl.
type elabCase struct {
	name  string
	panic session.PanicStrategy
	decl  func(w *world)
}

func runElabCases(t *testing.T, group string, cases []elabCase, passes ...*pass) {
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t, c.panic)
			c.decl(w)
			var fs []func(*middle.Ctxt, *mir.Body)
			for _, p := range passes {
				fs = append(fs, p.run)
			}
			checkPasses(t, w, readTestdata(t, group+"/"+c.name+".before.mir"), readTestdata(t, group+"/"+c.name+".after.mir"), fs...)
		})
	}
}

// declElabCases declares the items of testdata/elaborate_drops/cases.rs.
func declElabCases(w *world) {
	w.tupleStruct("S", nil, "i32")
	w.dropImpl("S")
	w.structDef("P", nil, field{"a", "S"}, field{"b", "S"})
	w.enumDef("E", nil, tupleVariant("A", "S"), tupleVariant("B", "S", "S"), tupleVariant("C"))
	w.fn("drop", []string{"T"}, "()", "T")
	w.dropImpl("Box") // std: impl<T, A> Drop for Box<T, A>
	w.fn("new", []string{"T"}, "Box<T>", "T")
	w.fn("static_drop", nil, "()")
	w.fn("cond_drop", nil, "()", "bool")
	w.fn("tuple_partial", nil, "()", "bool")
	w.fn("enum_move", nil, "()", "E")
	w.fn("boxed", nil, "()", "Box<S>", "bool")
	w.fn("box_static", nil, "()")
	w.fn("array_move", nil, "()", "[S; 3]")
	w.fn("array_sub", nil, "()", "[S; 4]")
	w.fn("replace", nil, "()", "S")
	w.fn("replace_cond", nil, "()", "bool")
	w.fn("ladder", nil, "()", "bool")
	w.fn("slice_drop", nil, "()", "Box<[S]>")
}

func TestElaborateDrops(t *testing.T) {
	var cases []elabCase
	for _, n := range []string{"static_drop", "cond_drop", "tuple_partial", "enum_move", "boxed", "box_static",
		"array_move", "array_sub", "replace", "replace_cond", "ladder", "slice_drop"} {
		cases = append(cases, elabCase{n, session.PanicUnwind, declElabCases})
	}
	for _, n := range []string{"cond_drop_abort", "ladder_abort", "enum_move_abort"} {
		cases = append(cases, elabCase{n, session.PanicAbort, declElabCases})
	}
	cases = append(cases, elabCase{"partial_move_struct", session.PanicUnwind, func(w *world) {
		w.tupleStruct("S", nil, "i32")
		w.dropImpl("S")
		w.structDef("P", nil, field{"a", "S"}, field{"b", "S"})
		w.fn("f", nil, "()", "bool")
	}})
	runElabCases(t, "elaborate_drops", cases, passElaborateDrops)
}
