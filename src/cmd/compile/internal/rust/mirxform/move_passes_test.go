package mirxform

import (
	"strings"
	"testing"

	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
)

// movePassCase is one golden test: testdata/opt/<pass>/<name>.{before,after}.mir
// were dumped by rustc -O around pass p.
type movePassCase struct {
	name  string
	panic session.PanicStrategy
}

// destPropWorld declares the items of testdata/opt/DestinationPropagation/dest_prop.rs.
func destPropWorld(t *testing.T, p session.PanicStrategy) *world {
	w := newWorld(t, p)
	w.fn("id", nil, "[u64; 4]", "[u64; 4]")
	w.fn("make", nil, "[u64; 4]")
	w.fn("opaque", []string{"T"}, "T", "T")
	w.fn("ret_copy", nil, "[u64; 4]", "[u64; 4]", "bool")
	w.fn("call_dest", nil, "u64", "u64")
	w.fn("loop_conflict", nil, "[u64; 4]", "usize")
	w.fn("borrowed", nil, "[u64; 4]", "[u64; 4]")
	w.fn("swap_temps", nil, "(u64, u64)", "u64", "u64")
	return w
}

// runMovePassGoldens runs p on each case's before-dump and compares with
// the after-dump.
func runMovePassGoldens(t *testing.T, p *pass, mkWorld func(*testing.T, session.PanicStrategy) *world, cases []movePassCase) {
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := "opt/" + p.name + "/"
			before := readTestdata(t, dir+c.name+".before.mir")
			if !strings.Contains(before, " before "+p.name+"\n") {
				t.Fatalf("dump is not for pass %s", p.name)
			}
			w := mkWorld(t, c.panic)
			checkPasses(t, w, before, readTestdata(t, dir+c.name+".after.mir"), func(tcx *middle.Ctxt, b *mir.Body) {
				b.Phase = mir.PhaseRuntimePostCleanup
				p.run(tcx, b)
			})
		})
	}
}

// TestDestinationPropagationGolden: copies into the return place
// (ret_copy), call destinations merged into the return place and a copy
// in a loop that conflicts (call_dest, loop_conflict), borrowed locals
// left alone (borrowed), and chained renames between temps and arguments
// (swap_temps).
func TestDestinationPropagationGolden(t *testing.T) {
	runMovePassGoldens(t, passDestinationPropagation, destPropWorld, []movePassCase{
		{"ret_copy", session.PanicUnwind},
		{"call_dest", session.PanicUnwind},
		{"loop_conflict", session.PanicUnwind},
		{"borrowed", session.PanicUnwind},
		{"swap_temps", session.PanicUnwind},
	})
}

// moveElimWorld declares the items of testdata/opt/MoveElimination/move_elim.rs
// in an optimizing crate (so lifetime markers are emitted).
func moveElimWorld(t *testing.T, p session.PanicStrategy) *world {
	w := newWorld(t, p)
	w.tcx.Crate(w.krate).OptLevel = 2
	w.fn("opaque", []string{"T"}, "T", "T")
	w.fn("observe", []string{"T"}, "()", "&T")
	w.structDef("Pair", nil, field{"a", "[u64; 4]"}, field{"b", "[u64; 4]"})
	w.enumDef("E", nil, tupleVariant("A", "[u64; 4]"), tupleVariant("B", "u32"))
	w.fn("tail_copy", nil, "[u64; 4]", "[u64; 4]")
	w.fn("nested", nil, "Pair", "[u64; 4]", "[u64; 4]")
	w.fn("enum_agg", nil, "E", "[u64; 4]")
	w.fn("swap_tuple", nil, "([u64; 4], [u64; 4])", "([u64; 4], [u64; 4])")
	w.fn("branches", nil, "[u64; 4]", "bool", "[u64; 4]")
	w.fn("index", nil, "[u64; 4]", "[[u64; 4]; 3]", "usize")
	return w
}

// TestTailCopyToMoveGolden: the final copy into the return place of an
// address-observed local (tail_copy), copies on several goto paths to one
// return (branches), and an aggregate operand in the tail block whose scan
// stops at the preceding call (enum_agg).
func TestTailCopyToMoveGolden(t *testing.T) {
	runMovePassGoldens(t, passTailCopyToMove, moveElimWorld, []movePassCase{
		{"tail_copy", session.PanicUnwind},
		{"branches", session.PanicUnwind},
		{"enum_agg", session.PanicUnwind},
	})
}

// TestMoveEliminationGolden: a borrowed local unified with the return
// place (tail_copy), struct and enum aggregates built in place with a
// discriminant write (nested, enum_agg), a swapped tuple needing the
// aliasing fixup (swap_tuple), storage reconstruction across branches
// (branches) and an Index local kept bare (index).
func TestMoveEliminationGolden(t *testing.T) {
	runMovePassGoldens(t, passMoveElimination, moveElimWorld, []movePassCase{
		{"tail_copy", session.PanicUnwind},
		{"nested", session.PanicUnwind},
		{"enum_agg", session.PanicUnwind},
		{"swap_tuple", session.PanicUnwind},
		{"branches", session.PanicUnwind},
		{"index", session.PanicUnwind},
	})
}
