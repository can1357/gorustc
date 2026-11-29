package coroutine

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirxform"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// asyncDropWorld declares the items of testdata/src/async_drop.rs.
func asyncDropWorld(t *testing.T) *world {
	w := newCoroutineWorld(t, session.PanicUnwind)
	w.tupleStruct("D", nil, "u32")
	w.dropImpl("D")
	w.asyncFn("noop", nil, "()")
	w.asyncFn("holds_drop", nil, "u32")
	w.asyncFn("drop_arg", nil, "u32", "D")
	w.unitStruct("E", nil)
	w.enumDef("Result", []string{"T", "E"}, tupleVariant("Ok", "T"), tupleVariant("Err", "E"))
	w.enumDef("ControlFlow", []string{"B", "C"}, tupleVariant("Continue", "C"), tupleVariant("Break", "B"))
	w.trait("Try", nil, "branch(Self) -> Self")
	w.trait("FromResidual", []string{"R"}, "from_residual(R) -> Self")
	w.asyncFn("res", nil, "Result<u32, E>")
	w.asyncFn("question", nil, "Result<u32, E>")
	return w
}

func TestTransformAsyncDrop(t *testing.T) {
	w := asyncDropWorld(t)
	for _, name := range []string{"noop", "holds_drop", "drop_arg", "res", "question"} {
		t.Run(name, func(t *testing.T) { checkTransform(t, w, "async_drop."+name+"-_closure_0_") })
	}
}

// TestTransformPanicAbort checks the transform without unwinding: no
// poisoning, no ResumedAfterPanic state.
func TestTransformPanicAbort(t *testing.T) {
	w := newCoroutineWorld(t, session.PanicAbort)
	w.tupleStruct("D", nil, "u32")
	w.dropImpl("D")
	w.asyncFn("noop", nil, "()")
	co := w.asyncFn("holds_drop", nil, "u32")
	b := w.parseMirBody(readTestdata(t, dumpPath("async_drop.holds_drop-_closure_0_", "before")))
	StateTransform(w.tcx, b)
	for _, bd := range b.BasicBlocks.All() {
		for _, s := range bd.Statements {
			if s.Kind == mir.StmtSetDiscriminant && s.VariantIndex == mir.CoroutinePoisoned {
				t.Errorf("%v: poisoned state set without unwinding", co)
			}
		}
	}
	sw := b.Block(0).Term().Kind
	if got := len(asSwitch(t, sw).Targets.Values); got != 3 {
		t.Errorf("entry switch has %d cases, want 3 (unresumed, returned, suspend0)", got)
	}
}

// asyncBlockWorld declares the items of testdata/src/async_block.rs.
type asyncBlockDefs struct {
	closure, closureRef, shims0, shims1, shimRef [3]base.DefId // closure, coroutine, synthetic
}

func asyncBlockWorld(t *testing.T) (*world, asyncBlockDefs) {
	w := newCoroutineWorld(t, session.PanicUnwind)
	w.tupleStruct("D", nil, "u32")
	w.dropImpl("D")
	w.asyncFn("noop", nil, "()")
	var defs asyncBlockDefs

	byMove := w.fn("by_move", nil, "()", "D")
	w.coroutine(coroutineSpec{parent: byMove, path: "by_move::{closure#0}", text: "async block@src/async_block.rs:14:10: 14:20",
		kind: asyncBlockKind, resume: "ResumeTy", yield: "()", ret: "()", upvars: []string{"u32"}})
	byRef := w.fn("by_ref", nil, "()", "&D", "u32")
	w.coroutine(coroutineSpec{parent: byRef, path: "by_ref::{closure#0}", text: "async block@src/async_block.rs:21:10: 21:15",
		kind: asyncBlockKind, resume: "ResumeTy", yield: "()", ret: "()", upvars: []string{"&D", "&u32"}})

	field0 := ty.HirProjection{Ty: ty.Types.U32, Kind: ty.HirProjectionKind{Tag: ty.ProjField}}
	byValue := ty.UpvarCapture{Kind: ty.CaptureByValue}
	byImmRef := ty.ByRefCapture(ty.BorrowImmutable)
	dTy := func() *ty.Ty { return w.typeOf[w.lookup("D")] }

	// async move |x: u32| { noop().await; d.0 + x }
	fClosure := w.fn("closure", nil, "()", "D")
	c, co, syn := w.asyncClosure(asyncClosureSpec{parent: fClosure, path: "closure::{closure#0}",
		closureText: "async closure@src/async_block.rs:28:13: 28:32", bodyText: "async closure body@src/async_block.rs:28:33: 31:6",
		kind: ty.ClosureFn, inputs: []string{"u32"}, ret: "u32", upvars: []string{"u32"}, byRefUpvars: []string{"&u32"}})
	defs.closure = [3]base.DefId{c, co, syn}
	w.setCaptures(c, upvarCapture(c, "d", 1, dTy(), byValue, field0))
	w.setCaptures(co, upvarCapture(co, "x", 2, ty.Types.U32, byValue), upvarCapture(co, "d", 1, dTy(), byImmRef, field0))

	// async |x: u32| { noop().await; d.0 + x }
	fClosureRef := w.fn("closure_ref", nil, "()", "D")
	c, co, syn = w.asyncClosure(asyncClosureSpec{parent: fClosureRef, path: "closure_ref::{closure#0}",
		closureText: "async closure@src/async_block.rs:36:13: 36:27", bodyText: "async closure body@src/async_block.rs:36:28: 39:6",
		kind: ty.ClosureFn, inputs: []string{"u32"}, ret: "u32", upvars: []string{"&u32"}, byRefUpvars: []string{"&u32"}})
	defs.closureRef = [3]base.DefId{c, co, syn}
	w.setCaptures(c, upvarCapture(c, "d", 1, dTy(), byImmRef, field0))
	w.setCaptures(co, upvarCapture(co, "x", 2, ty.Types.U32, byValue), upvarCapture(co, "d", 1, dTy(), byImmRef, field0))

	// async move |x: u32| { noop().await; x + y }
	fShims := w.fn("shims", nil, "()", "u32")
	c, co, syn = w.asyncClosure(asyncClosureSpec{parent: fShims, path: "shims::{closure#0}",
		closureText: "async closure@src/async_block.rs:55:13: 55:32", bodyText: "async closure body@src/async_block.rs:55:33: 58:6",
		kind: ty.ClosureFn, inputs: []string{"u32"}, ret: "u32", upvars: []string{"u32"}, byRefUpvars: []string{"&u32"}})
	defs.shims0 = [3]base.DefId{c, co, syn}
	w.setCaptures(c, upvarCapture(c, "y", 1, ty.Types.U32, byValue))
	w.setCaptures(co, upvarCapture(co, "x", 2, ty.Types.U32, byValue), upvarCapture(co, "y", 1, ty.Types.U32, byImmRef))

	// async move |x: u32| { noop().await; x + *r } with r: &u32
	c, co, syn = w.asyncClosure(asyncClosureSpec{parent: fShims, path: "shims::{closure#1}",
		closureText: "async closure@src/async_block.rs:61:14: 61:33", bodyText: "async closure body@src/async_block.rs:61:34: 64:6",
		kind: ty.ClosureFn, inputs: []string{"u32"}, ret: "u32", upvars: []string{"&u32"}, byRefUpvars: []string{"&u32"}})
	defs.shims1 = [3]base.DefId{c, co, syn}
	refU32 := ty.NewImmRef(ty.Types.U32)
	deref := ty.HirProjection{Ty: ty.Types.U32, Kind: ty.HirProjectionKind{Tag: ty.ProjDeref}}
	w.setCaptures(c, upvarCapture(c, "r", 3, refU32, byValue))
	w.setCaptures(co, upvarCapture(co, "x", 2, ty.Types.U32, byValue), upvarCapture(co, "r", 3, refU32, byImmRef, deref))

	// async move |x: u32| x + *y with y: &'static u32
	fShimRef := w.fn("shim_ref", nil, "()", "&u32")
	c, co, syn = w.asyncClosure(asyncClosureSpec{parent: fShimRef, path: "shim_ref::{closure#0}",
		closureText: "async closure@src/async_block.rs:75:13: 75:32", bodyText: "async closure body@src/async_block.rs:75:33: 75:39",
		kind: ty.ClosureFn, inputs: []string{"u32"}, ret: "u32", upvars: []string{"&u32"}, byRefUpvars: []string{"&u32"}})
	defs.shimRef = [3]base.DefId{c, co, syn}
	w.setCaptures(c, upvarCapture(c, "y", 4, refU32, byValue))
	w.setCaptures(co, upvarCapture(co, "x", 2, ty.Types.U32, byValue), upvarCapture(co, "y", 4, refU32, byImmRef, deref))
	return w, defs
}

// setCaptures records the captures of closure-like def.
func (w *world) setCaptures(def base.DefId, caps ...*ty.CapturedPlace) {
	w.typeinfo[def] = &ty.ClosureTypeInfo{Captures: caps}
}

func TestTransformAsyncBlock(t *testing.T) {
	w, _ := asyncBlockWorld(t)
	for _, name := range []string{"by_move-_closure_0_", "by_ref-_closure_0_",
		"closure-_closure_0_-_closure_0_", "closure-_closure_0_-_synthetic_0_",
		"closure_ref-_closure_0_-_closure_0_", "closure_ref-_closure_0_-_synthetic_0_",
		"shims-_closure_0_-_closure_0_", "shims-_closure_0_-_synthetic_0_",
		"shims-_closure_1_-_closure_0_", "shims-_closure_1_-_synthetic_0_",
		"shim_ref-_closure_0_-_closure_0_", "shim_ref-_closure_0_-_synthetic_0_"} {
		t.Run(name, func(t *testing.T) { checkTransform(t, w, "async_block."+name) })
	}
}

// TestByMoveBody builds the by-move bodies of async closures from the raw
// built by-ref bodies (gorustc's mir_built, rustc's `built` dump) and
// compares them with rustc's synthetic bodies. rustc's mir_built (and so
// its synthetic body) is the body after LintAndRemoveUninhabited and
// SimplifyCfg-initial, which keep false edges; gorustc's MIR has none (the
// parser turns them into gotos), so both sides are compared after running
// gorustc's mir_built passes on rustc's synthetic body. Those passes are
// idempotent, which makes the comparison exact if the by-move body was
// built from the post-pass body and fail on block structure otherwise.
func TestByMoveBody(t *testing.T) {
	w, defs := asyncBlockWorld(t)
	for _, c := range []struct {
		name string
		defs [3]base.DefId
	}{
		{"closure-_closure_0_", defs.closure},
		{"closure_ref-_closure_0_", defs.closureRef},
		{"shims-_closure_0_", defs.shims0},
		{"shims-_closure_1_", defs.shims1},
		{"shim_ref-_closure_0_", defs.shimRef},
	} {
		t.Run(c.name, func(t *testing.T) {
			co, syn := c.defs[1], c.defs[2]
			raw := w.parseMirBody(readTestdata(t, "dumps/async_block."+c.name+"-_closure_0_.raw_built.mir"))
			nRaw := raw.BasicBlocks.Len()
			simplified := raw.Clone()
			mirxform.RunMirBuiltPasses(w.tcx, simplified)
			w.built[co] = raw
			if got := w.tcx.CoroutineByMoveBodyDefId(co); got != syn {
				t.Fatalf("by-move body def %v, want %v", got, syn)
			}
			if got := w.tcx.TypeOf(syn); got != w.typeOf[syn] {
				t.Errorf("type_of(synthetic) = %v, want %v", got, w.typeOf[syn])
			}
			if raw.BasicBlocks.Len() != nRaw {
				t.Errorf("the by-ref mir_built body was modified")
			}
			got := w.tcx.MirBuilt(syn).Borrow()
			if n := simplified.BasicBlocks.Len(); got.BasicBlocks.Len() != n {
				t.Errorf("by-move body has %d blocks, the by-ref body %d after mir_built passes (%d raw)", got.BasicBlocks.Len(), n, nRaw)
			}
			want := w.parseMirBody(readTestdata(t, "dumps/async_block."+c.name+"-_synthetic_0_.built.mir"))
			mirxform.RunMirBuiltPasses(w.tcx, want)
			if g, x := w.printMir(got), w.printMir(want); g != x {
				t.Errorf("by-move body mismatch\n--- diff\n%s", lineDiff(x, g))
			}
		})
	}
}

// TestConstructCoroutineInClosureShim compares the by-move and by-ref
// construction shims of async closures with rustc's.
func TestConstructCoroutineInClosureShim(t *testing.T) {
	w, defs := asyncBlockWorld(t)
	for _, c := range []struct {
		dump    string
		closure base.DefId
		byRef   bool
	}{
		{"shims-_closure_0_.by_move", defs.shims0[0], false},
		{"shim_ref-_closure_0_.by_ref", defs.shimRef[0], true},
	} {
		k := ty.InstanceKind{Tag: ty.InstConstructCoroutineInClosureShim, Def: c.closure, Flag: c.byRef}
		got := w.printMir(ConstructCoroutineInClosureShim(w.tcx, k))
		want := normalizeCoroutineSpans(normalizeDump(readTestdata(t, "dumps/async_block."+c.dump+".mir")))
		if got != want {
			t.Errorf("%s: shim mismatch\n--- got\n%s--- want\n%s--- diff\n%s", c.dump, got, want, lineDiff(want, got))
		}
	}
}

// genWorld declares the items of testdata/src/gen.rs.
func genWorld(t *testing.T) *world {
	w := newCoroutineWorld(t, session.PanicUnwind)
	w.asyncFn("noop", nil, "()")
	counter := w.fn("counter", nil, "()", "u32")
	w.coroutine(coroutineSpec{parent: counter, path: "counter::{closure#0}", text: "gen block@src/gen.rs:13:15: 13:23",
		kind: genBlockKind, resume: "()", yield: "u32", ret: "()", upvars: []string{"u32"}})
	agen := w.fn("agen", nil, "()", "u32")
	w.coroutine(coroutineSpec{parent: agen, path: "agen::{closure#0}", text: "async gen block@src/gen.rs:24:21: 24:35",
		kind: asyncGenKind, resume: "ResumeTy", yield: "Poll<Option<u32>>", ret: "()", upvars: []string{"u32"}})
	plain := w.fn("plain", nil, "()")
	w.coroutine(coroutineSpec{parent: plain, path: "plain::{closure#0}", text: "src/gen.rs:34:28: 34:36",
		kind: movableKind, resume: "u32", yield: "u32", ret: "u32"})
	w.fn("use_ref", nil, "()", "&u32")
	immovable := w.fn("immovable", nil, "()")
	w.coroutine(coroutineSpec{parent: immovable, path: "immovable::{closure#0}", text: "src/gen.rs:45:28: 45:43",
		kind: staticKind, resume: "u32", yield: "u32", ret: "()"})
	return w
}

func TestTransformGen(t *testing.T) {
	w := genWorld(t)
	for _, name := range []string{"counter", "agen", "plain", "immovable", "noop"} {
		t.Run(name, func(t *testing.T) { checkTransform(t, w, "gen."+name+"-_closure_0_") })
	}
}

func TestLayoutGen(t *testing.T) {
	checkLayouts(t, genWorld(t), "gen", []string{"counter", "agen", "plain", "immovable"})
}
