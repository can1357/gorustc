package coroutine

import (
	"testing"

	"cmd/compile/internal/rust/dataflow"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// Direct tests of locals_live_across_suspend_points and the storage
// conflict matrix on small hand-written CFGs.

// livenessWorld declares a movable coroutine `f::{closure#0}` (type text
// `{coroutine@m}`) and an immovable one `g::{closure#0}` (`{static
// coroutine@s}`), both `|u32| -> u32 yield u32`.
func livenessWorld(t *testing.T) *world {
	w := newCoroutineWorld(t, session.PanicUnwind)
	w.fn("use_ref", nil, "()", "&u32")
	w.fn("make", nil, "u32")
	f := w.fn("f", nil, "()")
	w.coroutine(coroutineSpec{parent: f, path: "f::{closure#0}", text: "m", kind: movableKind, resume: "u32", yield: "u32", ret: "u32"})
	g := w.fn("g", nil, "()")
	w.coroutine(coroutineSpec{parent: g, path: "g::{closure#0}", text: "s", kind: staticKind, resume: "u32", yield: "u32", ret: "u32"})
	return w
}

// liveness parses body and returns its liveness info.
func liveness(t *testing.T, w *world, src string) (*mir.Body, *livenessInfo) {
	b := w.parseMirBody(src)
	movable := b.CoroutineKind().GetMovability() == ty.Movable
	return b, localsLiveAcrossSuspendPoints(b, dataflow.AlwaysStorageLiveLocals(b), movable)
}

func savedList(info *livenessInfo) []mir.Local { return info.savedLocals.locals }

func eqLocals(a, b []mir.Local) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// conflictPairs lists the storage conflicts as (row, col) pairs.
func conflictPairs(m *mir.BitMatrix) [][2]int {
	var out [][2]int
	for r := range m.Rows() {
		for _, c := range m.Row(r) {
			out = append(out, [2]int{r, c})
		}
	}
	return out
}

func eqPairs(a, b [][2]int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A local used after the yield is saved; one dead at the yield is not;
// the resume argument written by the yield is not.
func TestLivenessUsedAfterYield(t *testing.T) {
	w := livenessWorld(t)
	_, info := liveness(t, w, `
fn f::{closure#0}(_1: {coroutine@m}, _2: u32) -> u32
yields u32
{
    let mut _0: u32;
    let _3: u32;
    let _4: u32;
    let mut _5: u32;
    bb0: {
        StorageLive(_3);
        _3 = make() -> [return: bb1, unwind continue];
    }
    bb1: {
        StorageLive(_4);
        _4 = make() -> [return: bb2, unwind continue];
    }
    bb2: {
        StorageLive(_5);
        _5 = copy _4;
        StorageDead(_4);
        _2 = yield(move _5) -> [resume: bb3, drop: bb4];
    }
    bb3: {
        StorageDead(_5);
        _0 = Add(copy _3, copy _2);
        StorageDead(_3);
        return;
    }
    bb4: {
        StorageDead(_5);
        StorageDead(_3);
        coroutine_drop;
    }
}`)
	if got := savedList(info); !eqLocals(got, []mir.Local{3}) {
		t.Errorf("saved locals %v, want [_3]", got)
	}
	if got := len(info.liveLocalsAtSuspensionPoints); got != 1 {
		t.Fatalf("%d suspension points, want 1", got)
	}
	// Storage of _3 and _5 is live at the yield (_5 is the yielded
	// value, dead only after resumption).
	sl := info.storageLiveness[2]
	if sl == nil || !sl.Contains(3) || !sl.Contains(5) || sl.Contains(4) {
		t.Errorf("storage liveness at bb2 wrong")
	}
	if got := conflictPairs(info.storageConflicts); !eqPairs(got, [][2]int{{0, 0}}) {
		t.Errorf("conflicts %v, want [(0,0)]", got)
	}
}

// Locals live across different suspension points with disjoint storage
// do not conflict and may overlap; a local live across both conflicts
// with both.
func TestStorageConflictsOverlap(t *testing.T) {
	w := livenessWorld(t)
	b, info := liveness(t, w, `
fn f::{closure#0}(_1: {coroutine@m}, _2: u32) -> u32
yields u32
{
    let mut _0: u32;
    let _3: u32;
    let _4: u32;
    let _5: u32;
    bb0: {
        StorageLive(_5);
        _5 = make() -> [return: bb1, unwind continue];
    }
    bb1: {
        StorageLive(_3);
        _3 = make() -> [return: bb2, unwind continue];
    }
    bb2: {
        _2 = yield(const 0_u32) -> [resume: bb3, drop: bb5];
    }
    bb3: {
        StorageLive(_4);
        _4 = copy _3;
        StorageDead(_3);
        _2 = yield(const 1_u32) -> [resume: bb4, drop: bb5];
    }
    bb4: {
        _0 = Add(copy _4, copy _5);
        StorageDead(_4);
        StorageDead(_5);
        return;
    }
    bb5: {
        coroutine_drop;
    }
}`)
	if got := savedList(info); !eqLocals(got, []mir.Local{3, 4, 5}) {
		t.Fatalf("saved locals %v, want [_3 _4 _5]", got)
	}
	// _s0=_3 and _s1=_4 never have storage at the same time... except
	// during `_4 = copy _3`, where both are live: assignments between
	// saved locals must conflict.
	want := [][2]int{{0, 0}, {0, 1}, {0, 2}, {1, 0}, {1, 1}, {1, 2}, {2, 0}, {2, 1}, {2, 2}}
	if got := conflictPairs(info.storageConflicts); !eqPairs(got, want) {
		t.Errorf("conflicts %v, want %v", got, want)
	}
	ensureCoroutineFieldAssignmentsNeverAlias(b, &info.savedLocals, info.storageConflicts)
}

// Disjoint storage: _3 lives across the first yield only, _4 across the
// second only, and they are never storage-live together.
func TestStorageConflictsDisjoint(t *testing.T) {
	w := livenessWorld(t)
	_, info := liveness(t, w, `
fn f::{closure#0}(_1: {coroutine@m}, _2: u32) -> u32
yields u32
{
    let mut _0: u32;
    let _3: u32;
    let _4: u32;
    bb0: {
        StorageLive(_3);
        _3 = make() -> [return: bb1, unwind continue];
    }
    bb1: {
        _2 = yield(const 0_u32) -> [resume: bb2, drop: bb5];
    }
    bb2: {
        _0 = copy _3;
        StorageDead(_3);
        StorageLive(_4);
        _4 = make() -> [return: bb3, unwind continue];
    }
    bb3: {
        _2 = yield(const 1_u32) -> [resume: bb4, drop: bb6];
    }
    bb4: {
        _0 = copy _4;
        StorageDead(_4);
        return;
    }
    bb5: {
        StorageDead(_3);
        coroutine_drop;
    }
    bb6: {
        StorageDead(_4);
        coroutine_drop;
    }
}`)
	if got := savedList(info); !eqLocals(got, []mir.Local{3, 4}) {
		t.Fatalf("saved locals %v, want [_3 _4]", got)
	}
	if got := conflictPairs(info.storageConflicts); !eqPairs(got, [][2]int{{0, 0}, {1, 1}}) {
		t.Errorf("conflicts %v, want [(0,0) (1,1)]", got)
	}
}

// A local without storage markers is always live: when saved it conflicts
// with every saved local.
func TestStorageConflictsAlwaysLive(t *testing.T) {
	w := livenessWorld(t)
	_, info := liveness(t, w, `
fn f::{closure#0}(_1: {coroutine@m}, _2: u32) -> u32
yields u32
{
    let mut _0: u32;
    let _3: u32;
    let _4: u32;
    bb0: {
        _3 = make() -> [return: bb1, unwind continue];
    }
    bb1: {
        _2 = yield(const 0_u32) -> [resume: bb2, drop: bb5];
    }
    bb2: {
        StorageLive(_4);
        _4 = make() -> [return: bb3, unwind continue];
    }
    bb3: {
        _2 = yield(const 1_u32) -> [resume: bb4, drop: bb5];
    }
    bb4: {
        _0 = Add(copy _4, copy _3);
        StorageDead(_4);
        return;
    }
    bb5: {
        coroutine_drop;
    }
}`)
	if got := savedList(info); !eqLocals(got, []mir.Local{3, 4}) {
		t.Fatalf("saved locals %v, want [_3 _4]", got)
	}
	want := [][2]int{{0, 0}, {0, 1}, {1, 0}, {1, 1}}
	if got := conflictPairs(info.storageConflicts); !eqPairs(got, want) {
		t.Errorf("conflicts %v, want %v", got, want)
	}
}

// borrowSrc borrows _3 into _4 before the yield and uses only the
// reference afterwards.
func borrowSrc(path, text string) string {
	return `
fn ` + path + `(_1: {` + text + `}, _2: u32) -> u32
yields u32
{
    let mut _0: u32;
    let _3: u32;
    let _4: &u32;
    let _5: ();
    bb0: {
        StorageLive(_3);
        _3 = make() -> [return: bb1, unwind continue];
    }
    bb1: {
        StorageLive(_4);
        _4 = &_3;
        _2 = yield(const 0_u32) -> [resume: bb2, drop: bb4];
    }
    bb2: {
        _5 = use_ref(copy _4) -> [return: bb3, unwind continue];
    }
    bb3: {
        _0 = const 0_u32;
        StorageDead(_4);
        StorageDead(_3);
        return;
    }
    bb4: {
        coroutine_drop;
    }
}`
}

// In an immovable coroutine a borrowed local is saved while it is
// borrowed, even if only the reference is used after the yield; a movable
// coroutine relies on borrowck forbidding such borrows.
func TestLivenessBorrowed(t *testing.T) {
	w := livenessWorld(t)
	_, info := liveness(t, w, borrowSrc("g::{closure#0}", "static coroutine@s"))
	if got := savedList(info); !eqLocals(got, []mir.Local{3, 4}) {
		t.Errorf("immovable: saved locals %v, want [_3 _4]", got)
	}
	_, info = liveness(t, w, borrowSrc("f::{closure#0}", "coroutine@m"))
	if got := savedList(info); !eqLocals(got, []mir.Local{4}) {
		t.Errorf("movable: saved locals %v, want [_4]", got)
	}
}

// A local moved out before the yield and not borrowed needs no storage
// across it, even though its StorageDead comes later.
func TestLivenessMovedOut(t *testing.T) {
	w := livenessWorld(t)
	w.tupleStruct("S", nil, "u32")
	w.fn("consume", nil, "()", "S")
	_, info := liveness(t, w, `
fn f::{closure#0}(_1: {coroutine@m}, _2: u32) -> u32
yields u32
{
    let mut _0: u32;
    let _3: S;
    let _4: ();
    bb0: {
        StorageLive(_3);
        _3 = S(const 1_u32);
        _4 = consume(move _3) -> [return: bb1, unwind continue];
    }
    bb1: {
        _2 = yield(const 0_u32) -> [resume: bb2, drop: bb3];
    }
    bb2: {
        StorageDead(_3);
        _0 = copy _2;
        return;
    }
    bb3: {
        StorageDead(_3);
        coroutine_drop;
    }
}`)
	if got := savedList(info); len(got) != 0 {
		t.Errorf("saved locals %v, want none", got)
	}
}

// mir_coroutine_witnesses computes the layout on the promoted body; for
// the dumps it equals the StateTransform layout.
func TestMirCoroutineWitnesses(t *testing.T) {
	w := asyncBasicWorld(t)
	before := w.parseMirBody(readTestdata(t, dumpPath("async_basic.overlap-_closure_0_", "before")))
	after := w.parseMirBody(readTestdata(t, dumpPath("async_basic.overlap-_closure_0_", "after")))
	co := w.lookup("overlap::{closure#0}")
	provideMirPromoted(w, co, before)
	got := mirCoroutineWitnesses(w.tcx, co)
	if g, x := printLayout(w, got), printLayout(w, after.CoroutineLayoutRaw()); g != x {
		t.Errorf("witness layout\n--- got\n%s--- want\n%s", g, x)
	}
	if mirCoroutineWitnesses(w.tcx, w.lookup("overlap")) != nil {
		t.Errorf("witnesses of a non-coroutine")
	}
}
