package mirxform

// Tests of the MIR inliner (inline.go, inline_cycle.go, cost_checker.go)
// against rustc `-O -Zdump-mir=Inline|ForceInline` dumps. Callee bodies
// are the callees' optimized MIR from rustc `--emit=mir` of the same
// programs (testdata/opt/inline/{a,b}.rs).

import (
	"regexp"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// inlineWorld is a world whose functions have optimized MIR taken from
// rustc output, resolved as plain items (Fn::call on a closure resolves
// to the closure body).
type inlineWorld struct {
	*world
	optimized map[base.DefId]*mir.Body
	promoted  map[base.DefId]*mir.Body
	// exported lists non-#[inline] functions rustc's
	// cross_crate_inlinable accepts.
	exported map[base.DefId]bool
}

func newInlineWorld(t *testing.T, p session.PanicStrategy) *inlineWorld {
	w := &inlineWorld{world: shimWorld(t), optimized: map[base.DefId]*mir.Body{}, promoted: map[base.DefId]*mir.Body{}, exported: map[base.DefId]bool{}}
	w.tcx.Sess().Opts.Panic = p
	c := w.tcx.Crate(w.krate)
	c.OptLevel, c.OverflowChecks, c.DebugAssertions = 3, false, false
	// The goldens are rustc -O dumps: mir-opt-level 2, which gorustc only
	// uses under an explicit -Zmir-opt-level.
	w.tcx.Sess().Opts.MirOptions.MirOptLevel = 2
	tcx := w.tcx
	middle.OptimizedMirQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *mir.Body {
		if b := w.optimized[d]; b != nil {
			return b
		}
		base.Bugf("inline test: no optimized MIR for %v", d)
		return nil
	})
	middle.MirPromotedQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *mir.WithPromoted {
		if b := w.promoted[d]; b != nil {
			return &mir.WithPromoted{Body: mir.NewSteal(b), Promoted: mir.NewSteal(&[]*mir.Body{})}
		}
		if b := w.optimized[d]; b != nil {
			return &mir.WithPromoted{Body: mir.NewSteal(b), Promoted: mir.NewSteal(&[]*mir.Body{})}
		}
		base.Bugf("inline test: no mir_promoted for %v", d)
		return nil
	})
	middle.IsMirAvailableQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) bool { return w.optimized[d] != nil })
	middle.CrossCrateInlinableQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) bool {
		switch tcx.CodegenFnAttrs(d).Inline {
		case middle.InlineHint, middle.InlineAlways, middle.InlineForce:
			return true
		case middle.InlineNever:
			return false
		}
		return w.exported[d]
	})
	middle.ResolveInstanceRawQuery.ProvideFor(tcx, func(_ *middle.Ctxt, in middle.InstanceInput) middle.ResolveInstanceResult {
		if fnCall, ok := w.names["Fn::call"]; ok && in.Def == fnCall {
			self := in.Args.TypeAt(0)
			if self.Kind() == ty.Closure {
				return middle.ResolveInstanceResult{Instance: ty.NewInstance(self.DefId(), self.Args()), OK: true}
			}
			return middle.ResolveInstanceResult{}
		}
		if w.intrinsics[in.Def] != nil {
			return middle.ResolveInstanceResult{Instance: ty.Instance{Def: ty.InstanceKind{Tag: ty.InstIntrinsic, Def: in.Def}, Args: in.Args}, OK: true}
		}
		return middle.ResolveInstanceResult{Instance: ty.NewInstance(in.Def, in.Args), OK: true}
	})
	middle.MirCallgraphCyclicQuery.ProvideFor(tcx, mirCallgraphCyclicProvider)
	middle.MirInlinerCalleesQuery.ProvideFor(tcx, mirInlinerCalleesProvider)
	middle.AttrsQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) []*syntax.Attribute { return nil })
	return w
}

// setInline gives def the inline attribute a (and flags).
func (w *inlineWorld) setInline(name string, a middle.InlineAttr, flags middle.CodegenFnAttrFlags) {
	w.attrs[w.lookup(name)] = &middle.CodegenFnAttrs{Inline: a, Flags: flags}
}

var inlinedScope = regexp.MustCompile(`scope (\d+) \(inlined [^\n]*\) \{`)

// stripInlined removes the `(inlined callee)` annotations of scopes,
// which the MIR text parser does not read (scope lines are not compared).
func stripInlined(s string) string { return inlinedScope.ReplaceAllString(s, "scope $1 {") }

// mirSection returns the body `fn name(...)` of an --emit=mir file.
func mirSection(t *testing.T, src, name string) string {
	t.Helper()
	start := strings.Index(src, "\nfn "+name+"(")
	if start < 0 {
		t.Fatalf("no body %s", name)
	}
	end := strings.Index(src[start:], "\n}\n")
	return src[start : start+end+3]
}

// addOptimized parses the optimized MIR of each named function from
// file (renames maps rustc names to world names).
func (w *inlineWorld) addOptimized(t *testing.T, file string, renames map[string]string, names ...string) {
	t.Helper()
	src := readTestdata(t, "opt/inline/"+file)
	for from, to := range renames {
		src = strings.ReplaceAll(src, from, to)
	}
	for _, n := range names {
		b := w.parseMirBody(stripInlined(mirSection(t, src, n)))
		b.Phase = mir.PhaseRuntimeOptimized
		w.optimized[w.lookup(n)] = b
	}
}

// checkInline runs pass on the before dump of golden and compares with
// the after dump.
func (w *inlineWorld) checkInline(t *testing.T, golden string, run func(*middle.Ctxt, *mir.Body), renames map[string]string) *mir.Body {
	t.Helper()
	rename := func(s string) string {
		for from, to := range renames {
			s = strings.ReplaceAll(s, from, to)
		}
		return stripInlined(s)
	}
	b := w.parseMirBody(rename(readTestdata(t, "opt/inline/"+golden+".before.mir")))
	b.Phase = mir.PhaseRuntimePostCleanup
	run(w.tcx, b)
	checkBody(t, w.world, b, rename(readTestdata(t, "opt/inline/"+golden+".after.mir")))
	return b
}

// aWorld declares the items of a.rs.
func aWorld(t *testing.T) *inlineWorld {
	w := newInlineWorld(t, session.PanicUnwind)
	w.fn("add", nil, "i32", "i32", "i32")
	w.setInline("add", middle.InlineHint, 0)
	w.fn("simple", nil, "i32", "i32")
	w.fn("always", nil, "u32", "u32")
	w.setInline("always", middle.InlineAlways, 0)
	w.fn("never", nil, "u32", "u32")
	w.setInline("never", middle.InlineNever, 0)
	w.fn("wrapping_add_u32", nil, "u32", "u32", "u32")
	w.setInline("wrapping_add_u32", middle.InlineHint, 0)
	w.fn("attrs", nil, "u32", "u32")
	w.fn("gen", []string{"T"}, "(T, T)", "T")
	w.setInline("gen", middle.InlineHint, 0)
	w.fn("generic", nil, "(u8, u8)", "u8")
	w.addOptimized(t, "a.mir", nil, "add", "always", "never", "gen")
	// core's `u32::wrapping_add` as optimized in core.
	b := w.parseMirBody(`fn wrapping_add_u32(_1: u32, _2: u32) -> u32 {
		let mut _0: u32;
		bb0: { _0 = Add(copy _1, copy _2); return; }
	}`)
	b.Phase = mir.PhaseRuntimeOptimized
	w.optimized[w.lookup("wrapping_add_u32")] = b
	return w
}

var aRenames = map[string]string{"core::num::<impl u32>::wrapping_add": "wrapping_add_u32"}

func TestInlineSimple(t *testing.T) {
	w := aWorld(t)
	b := w.checkInline(t, "simple", runInline, nil)
	// The callee's outermost scope hangs off the callsite scope and
	// records the inlined instance; the callee's own scope (where
	// wrapping_add was inlined) points to it.
	if len(b.SourceScopes) != 3 {
		t.Fatalf("got %d scopes, want 3", len(b.SourceScopes))
	}
	s := b.SourceScopes[1]
	if s.Inlined == nil || s.Inlined.Instance.DefId() != w.lookup("add") || s.ParentScope != mir.OutermostSourceScope || s.InlinedParentScope != mir.NoSourceScope {
		t.Errorf("bad inlined scope %+v", s)
	}
	if s2 := b.SourceScopes[2]; s2.ParentScope != 1 || s2.InlinedParentScope != 1 {
		t.Errorf("bad nested scope %+v", s2)
	}
}

func TestInlineAlwaysNever(t *testing.T) { aWorld(t).checkInline(t, "attrs", runInline, aRenames) }

func TestInlineGeneric(t *testing.T) { aWorld(t).checkInline(t, "generic", runInline, nil) }

// bWorld declares the items of b.rs.
func bWorld(t *testing.T, p session.PanicStrategy) *inlineWorld {
	w := newInlineWorld(t, p)
	// b.rs is compiled with -Zinline-mir-hint-threshold=1000.
	w.tcx.Sess().Opts.MirOptions.InlineMirHintThreshold = 1000
	w.tupleStruct("D", nil, "u32")
	w.dropImpl("D")
	w.fn("sink", nil, "()", "u32")
	w.setInline("sink", middle.InlineNever, 0)
	w.fn("with_drop", nil, "u32", "D")
	w.setInline("with_drop", middle.InlineHint, 0)
	w.fn("drops", nil, "u32", "D")
	w.fn("f", nil, "u32", "u32")
	w.setInline("f", middle.InlineHint, 0)
	w.fn("g", nil, "u32", "u32")
	w.setInline("g", middle.InlineHint, 0)
	w.fn("tc_inner", nil, "u32", "u32")
	w.setInline("tc_inner", middle.InlineNever, middle.AttrTrackCaller)
	w.fn("tc", nil, "u32", "u32")
	w.setInline("tc", middle.InlineHint, middle.AttrTrackCaller)
	w.fn("track", nil, "u32", "u32")
	w.fn("forced", nil, "u32", "u32")
	w.setInline("forced", middle.InlineForce, 0)
	w.fn("force", nil, "u32", "u32")
	w.fn("prom", nil, "&[u32; 3]")
	w.setInline("prom", middle.InlineHint, 0)
	w.fn("promoted_fn", nil, "u32")
	w.promotedTy = w.ty("&[u32; 3]")
	file := "b_unwind.mir"
	if p == session.PanicAbort {
		file = "b_abort.mir"
	}
	w.addOptimized(t, file, nil, "with_drop", "f", "g", "tc_inner", "tc", "forced", "prom", "sink")
	for _, n := range []string{"f", "g"} {
		b := w.parseMirBody(readTestdata(t, "opt/inline/"+n+".before.mir"))
		w.promoted[w.lookup(n)] = b
	}
	return w
}

func TestInlineDropUnwind(t *testing.T) {
	bWorld(t, session.PanicUnwind).checkInline(t, "drops", runInline, nil)
}

func TestInlineDropAbort(t *testing.T) {
	bWorld(t, session.PanicAbort).checkInline(t, "drops_abort", runInline, nil)
}

// TestInlineCycle: f and g call each other; neither is inlined into the
// other.
func TestInlineCycle(t *testing.T) {
	w := bWorld(t, session.PanicUnwind)
	w.checkInline(t, "f", runInline, nil)
	w.checkInline(t, "g", runInline, nil)
}

func TestInlineTrackCaller(t *testing.T) {
	bWorld(t, session.PanicUnwind).checkInline(t, "track", runInline, nil)
}

func TestForceInline(t *testing.T) {
	bWorld(t, session.PanicUnwind).checkInline(t, "force_forceinline", runForceInline, nil)
}

// TestInlinePromoted: the callee's promoted constant moves into the
// caller, with its required consts and mentioned items.
func TestInlinePromoted(t *testing.T) {
	w := bWorld(t, session.PanicUnwind)
	prom := w.optimized[w.lookup("prom")]
	promConst := *prom.Block(0).Statements[0].Rvalue.(*mir.Use).Operand.Const
	prom.RequiredConsts = []mir.ConstOperand{promConst}
	sinkItem := mir.Spanned[mir.MentionedItem]{Node: mir.MentionedItem{Kind: mir.MentionedFn, Ty: w.tcx.TypeOf(w.lookup("sink"))}}
	prom.MentionedItems = []mir.Spanned[mir.MentionedItem]{sinkItem}
	calleeItem := mir.Spanned[mir.MentionedItem]{Node: mir.MentionedItem{Kind: mir.MentionedFn, Ty: w.tcx.TypeOf(w.lookup("prom"))}}
	other := mir.Spanned[mir.MentionedItem]{Node: mir.MentionedItem{Kind: mir.MentionedFn, Ty: w.tcx.TypeOf(w.lookup("g"))}}

	b := w.parseMirBody(strings.ReplaceAll(readTestdata(t, "opt/inline/promoted.before.mir"), "fn promoted(", "fn promoted_fn("))
	b.Phase = mir.PhaseRuntimePostCleanup
	b.MentionedItems = []mir.Spanned[mir.MentionedItem]{calleeItem, other}
	runInline(w.tcx, b)
	checkBody(t, w.world, b, stripInlined(strings.ReplaceAll(readTestdata(t, "opt/inline/promoted.after.mir"), "fn promoted(", "fn promoted_fn(")))
	if len(b.RequiredConsts) != 1 || b.RequiredConsts[0].Const != promConst.Const {
		t.Errorf("required consts = %v", b.RequiredConsts)
	}
	if len(b.MentionedItems) != 2 || b.MentionedItems[0] != other || b.MentionedItems[1] != sinkItem {
		t.Errorf("mentioned items = %v", b.MentionedItems)
	}
}

// TestInlineClosure inlines `call::<closure>` and then the closure body
// reached through `<F as Fn>::call`, unpacking the argument tuple.
func TestInlineClosure(t *testing.T) {
	w := newInlineWorld(t, session.PanicUnwind)
	w.fn("clo", nil, "u32", "u32")
	w.fn("call", []string{"F"}, "u32", "&F", "u32")
	w.setInline("call", middle.InlineHint, 0)
	c := w.closureTy(ty.ClosureFn, "fn(u32) -> u32", "&u32")
	w.names["closure0"] = c.DefId()
	w.typeOf[c.DefId()] = c
	w.sigs[c.DefId()] = ty.NewFnSig([]*ty.Ty{ty.NewImmRef(c), ty.Types.U32}, ty.Types.U32, false, ty.Safe, ty.AbiRustCall)
	w.addOptimized(t, "b_unwind.mir", map[string]string{"clo::{closure#0}(": "closure0("}, "call", "closure0")
	// The MIR text parser does not read closure aggregates; the
	// statement is irrelevant to inlining.
	w.checkInline(t, "clo", runInline, map[string]string{"{closure@b.rs:26:37: 26:45} { x: move _3 }": "move _3"})
}

// TestCostChecker checks the cost model on a hand-written body.
func TestCostChecker(t *testing.T) {
	w := aWorld(t)
	b := w.parseMirBody(`fn add(_1: i32, _2: i32) -> i32 {
		let mut _0: i32;
		let mut _3: bool;
		bb0: { _3 = Lt(copy _1, copy _2); switchInt(move _3) -> [0: bb1, otherwise: bb2]; }
		bb1: { _0 = never(const 1_u32) -> [return: bb3, unwind: bb4]; }
		bb2: { unreachable; }
		bb3: { return; }
		bb4 (cleanup): { resume; }
	}`)
	env := w.tcx.TypingEnvPostAnalysis(w.lookup("add"))
	c := newCostChecker(w.tcx, env, nil, b, b.Source.DefId().Krate)
	c.addFunctionLevelCosts()
	for bb := range b.BasicBlocks.All() {
		c.visitBlock(mir.BasicBlock(bb))
	}
	// assign 5 + switch 5 + call 25 + landing pad 50 + resume 45 = 130;
	// bonus: single call 25 + unreachable 5.
	if c.cost() != 100 || c.bonus() != 30 {
		t.Errorf("cost %d bonus %d, want 100 30", c.cost(), c.bonus())
	}
	if !isCallLike(b.Block(1).Term()) || isCallLike(b.Block(0).Term()) {
		t.Error("isCallLike")
	}
}

// TestCallgraphCyclic checks the cycle query directly: f and g are on a
// cycle through each other; add is on none.
func TestCallgraphCyclic(t *testing.T) {
	w := bWorld(t, session.PanicUnwind)
	f, g := w.lookup("f"), w.lookup("g")
	cf := w.tcx.MirCallgraphCyclic(f)
	if cf == nil || !cf.Contains(g) || cf.Contains(f) || len(cf.Defs) != 1 {
		t.Errorf("cyclic(f) = %v", cf)
	}
	cg := w.tcx.MirCallgraphCyclic(g)
	if cg == nil || !cg.Contains(f) || len(cg.Defs) != 1 {
		t.Errorf("cyclic(g) = %v", cg)
	}
	ct := w.tcx.MirCallgraphCyclic(w.lookup("tc"))
	if ct == nil || len(ct.Defs) != 0 {
		t.Errorf("cyclic(tc) = %v", ct)
	}
	callees := w.tcx.MirInlinerCallees(ty.Item(f))
	if len(callees) != 1 || callees[0].DefId() != g {
		t.Errorf("callees(f) = %v", callees)
	}
}
