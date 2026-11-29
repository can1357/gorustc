package mirxform

import (
	"strings"
	"testing"

	"cmd/compile/internal/rust/session"
)

// jumpThreadingWorld declares the items of
// testdata/opt/JumpThreading/jt.rs.
func jumpThreadingWorld(t *testing.T, p session.PanicStrategy) *world {
	w := newWorld(t, p)
	w.fn("opaque", nil, "u32", "u32")
	w.intrinsic("rotate_left", []string{"T"}, "T", "T", "u32")
	w.enumDef("Result", []string{"T", "E"}, tupleVariant("Ok", "T"), tupleVariant("Err", "E"))
	w.enumDef("E", nil, tupleVariant("A", "u8"), tupleVariant("B", "u16"), tupleVariant("C", "u32"))
	w.fn("simple", nil, "u32", "bool")
	w.fn("three_way", nil, "u32", "u8")
	w.fn("result_ok", nil, "Result<u32, u32>", "u32")
	w.fn("set_discr", nil, "u32", "u8")
	w.fn("ne_chain", nil, "u32", "u8")
	w.fn("not_join", nil, "u32", "bool", "u32")
	w.fn("costly", nil, "u32", "bool", "u32")
	w.fn("loop_header", nil, "u32", "u32")
	w.fn("option_flag", nil, "u32", "Option<u32>")
	return w
}

// runOptGoldens runs p on testdata/opt/<p.name>/<name>.before.mir (dumped
// by rustc around p) and compares with <name>.after.mir.
func runOptGoldens(t *testing.T, p *pass, mkWorld func(*testing.T, session.PanicStrategy) *world, names ...string) {
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			dir := "opt/" + p.name + "/"
			before := readTestdata(t, dir+name+".before.mir")
			if !strings.Contains(before, " before "+p.name+"\n") {
				t.Fatalf("dump is not for pass %s", p.name)
			}
			after := readTestdata(t, dir+name+".after.mir")
			w := mkWorld(t, session.PanicUnwind)
			b := w.parseMirBody(before)
			b.Phase = dumpPhase["3-2"]
			p.run(w.tcx, b)
			checkBody(t, w, b, after)
		})
	}
}

// TestJumpThreadingGolden: threading through a join of constant
// assignments (simple), a multi-way switch (three_way), enum aggregates
// and discriminants (result_ok, set_discr), `!=` and `!` conditions
// rewritten onto their operands (ne_chain, not_join), no threading when
// the duplicated code is too costly or through a loop header (costly,
// loop_header), and a single-block chain with nothing to thread
// (option_flag).
func TestJumpThreadingGolden(t *testing.T) {
	runOptGoldens(t, passJumpThreading, jumpThreadingWorld,
		"simple", "three_way", "result_ok", "set_discr", "ne_chain", "not_join", "costly", "loop_header", "option_flag")
}
