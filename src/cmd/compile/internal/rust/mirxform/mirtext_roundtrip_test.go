package mirxform

import (
	"strings"
	"testing"

	"cmd/compile/internal/rust/session"
)

// partialMoveWorld declares the items of testdata/elaborate_drops/partial_move_struct.rs.
func partialMoveWorld(t *testing.T) *world {
	w := newWorld(t, session.PanicUnwind)
	w.tupleStruct("S", nil, "i32")
	w.dropImpl("S")
	w.structDef("P", nil, field{"a", "S"}, field{"b", "S"})
	w.fn("f", nil, "()", "bool")
	return w
}

// TestMirTextRoundTrip checks that rustc dumps parse and print back to
// themselves (modulo NormalizeForDiff).
func TestMirTextRoundTrip(t *testing.T) {
	w := partialMoveWorld(t)
	for _, f := range []string{"elaborate_drops/partial_move_struct.before.mir", "elaborate_drops/partial_move_struct.after.mir"} {
		src := readTestdata(t, f)
		b := w.parseMirBody(src)
		got := w.printMir(b)
		want := normalizeDump(src)
		if got != want {
			t.Errorf("%s: round trip mismatch\n%s", f, lineDiff(want, got))
		}
	}
}

// TestMirTextConstants checks named integer bounds and empty arrays.
func TestMirTextConstants(t *testing.T) {
	w := newWorld(t, session.PanicUnwind)
	w.fn("g", nil, "()")
	src := `fn g() -> () {
    let mut _0: ();
    let mut _1: bool;
    let mut _2: [i32; 0];
    let mut _3: bool;
    bb0: {
        _1 = Eq(const 10_i32, const i32::MIN);
        _3 = Eq(const 10_u8, const u8::MAX);
        _2 = [];
        _0 = const ();
        return;
    }
}
`
	got := w.printMir(w.parseMirBody(src))
	if want := normalizeDump(src); got != want {
		t.Errorf("round trip mismatch\n%s", lineDiff(want, got))
	}
}

// TestMirTextAggregateConstants checks the round trip of aggregate
// constants laid out into allocations.
func TestMirTextAggregateConstants(t *testing.T) {
	w := newWorld(t, session.PanicUnwind)
	w.structDef("P", nil, field{"x", "i32"}, field{"y", "u8"})
	w.fn("g", nil, "()")
	src := `fn g() -> () {
    let mut _0: ();
    let mut _1: (i32, bool);
    let mut _2: P;
    let mut _3: Option<u32>;
    let mut _4: [u8; 3];
    bb0: {
        _1 = const (7_i32, false);
        _2 = const P {{ x: 1_i32, y: 7_u8 }};
        _3 = const Option::<u32>::Some(5_u32);
        _4 = const [1_u8, 2_u8, 3_u8];
        _0 = const ();
        return;
    }
}
`
	b := w.parseMirBody(src)
	got := w.printMir(b)
	for _, want := range []string{"const (7_i32, false)", "const P {{ x: 1_i32, y: 7_u8 }}", "const Option::<u32>::Some(5_u32)", `const *b"\x01\x02\x03"`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if again := w.printMir(w.parseMirBody(got)); again != got {
		t.Errorf("not a fixpoint\n%s", lineDiff(got, again))
	}
}

// TestMirTextFloatsCompositesInlined checks float constants, composite
// variable debuginfo and inlined scope headers.
func TestMirTextFloatsCompositesInlined(t *testing.T) {
	w := newWorld(t, session.PanicUnwind)
	w.structDef("P", nil, field{"x", "i32"}, field{"y", "u8"})
	w.structDef("Q", nil, field{"p", "P"}, field{"z", "u8"})
	w.fn("g", nil, "()")
	src := `fn g() -> () {
    let mut _0: ();
    let mut _1: f64;
    let mut _2: f32;
    let mut _3: u8;
    let mut _4: u32;
    let mut _5: &str;
    let mut _6: &[u8; 3];
    scope 1 {
        debug ((t: (u32, u64)).0: u32) => _4;
        debug (((q: Q).0: P).1: u8) => _3;
        scope 2 (inlined core::num::<impl u8>::overflowing_add) {
        }
    }
    bb0: {
        _1 = const 1.5f64;
        _2 = const -3f32;
        _5 = const "a\\b\"c\n";
        _6 = const b"ab\x01";
        _0 = const ();
        return;
    }
}
`
	got := w.printMir(w.parseMirBody(src))
	for _, want := range []string{"const 1.5f64", "const -3f32", `const "a\\b\"c\n"`, `const b"ab\x01"`, "debug ((t: (u32, u64)).0: u32) => _4;", "debug (((q: Q).0: P).1: u8) => _3;"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
}
