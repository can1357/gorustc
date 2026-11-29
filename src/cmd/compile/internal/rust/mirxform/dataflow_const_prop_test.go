package mirxform

import (
	"testing"

	"cmd/compile/internal/rust/session"
)

// dataflowConstPropWorld declares the items of
// testdata/opt/DataflowConstProp/dcp.rs (dumped with -Zmir-opt-level=3
// -Coverflow-checks=on and GVN, Inline and SROA disabled so the pass sees
// foldable input).
func dataflowConstPropWorld(t *testing.T, p session.PanicStrategy) *world {
	w := newWorld(t, p)
	w.fn("opaque", []string{"T"}, "T", "T")
	w.structDef("P", nil, field{"x", "i32"}, field{"y", "i32"})
	w.fn("arith", nil, "u32")
	w.fn("checked", nil, "u8", "u8")
	w.fn("tuple_struct", nil, "i32")
	w.fn("branch", nil, "u32", "bool")
	w.fn("enum_discr", nil, "u32")
	w.fn("casts", nil, "(u8, f32, i64)")
	w.fn("slice_len", nil, "usize")
	w.fn("loop_const", nil, "u32", "u32")
	w.fn("pair_const", nil, "(u32, bool)")
	w.fn("index_const", nil, "u32", "[u32; 4]")
	w.fn("bitops", nil, "(u32, u32, bool)", "u32", "bool")
	return w
}

// TestDataflowConstPropGolden: folding of checked arithmetic through the
// (value, overflow) pair and its assert (arith, checked), tuple and
// struct constants built in temporary allocations (tuple_struct,
// pair_const), joins of equal and different values (branch), enum
// discriminants and constant switches (enum_discr), int/float casts
// (casts), slice lengths from unsizing casts (slice_len), loops (the
// loop-carried value is ⊤, loop_const), constant indices
// (index_const) and the one-sided simplifications of &, | and *
// (bitops).
func TestDataflowConstPropGolden(t *testing.T) {
	runOptGoldens(t, passDataflowConstProp, dataflowConstPropWorld,
		"arith", "checked", "tuple_struct", "branch", "enum_discr", "casts", "slice_len", "loop_const", "pair_const", "index_const", "bitops")
}
