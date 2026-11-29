package mirxform

import (
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// cfgWorld declares the items of testdata/cfg/cfg.rs.
func cfgWorld(t *testing.T, p session.PanicStrategy) *world {
	w := newWorld(t, p)
	w.tupleStruct("D", nil, "i32")
	w.dropImpl("D")
	w.fn("g", nil, "i32", "i32")
	nw := w.fn("nw", nil, "i32", "i32")
	w.attrs[nw] = &middle.CodegenFnAttrs{Flags: middle.AttrNeverUnwind}
	w.foreignFn("cfun", ty.AbiC, "i32", "i32")
	w.foreignFn("cufun", ty.AbiCUnwind, "i32", "i32")
	w.fn("chain", nil, "i32", "bool")
	w.fn("with_drop", nil, "i32", "bool")
	w.fnAbi("ext", ty.AbiC, nil, "i32", "i32")
	w.fn("calls", nil, "i32", "i32")
	w.fn("calls_drop", nil, "i32", "i32")
	w.fn("fptr", nil, "i32", "fn(i32) -> i32", "i32")
	w.fn("zst", nil, "i32", "i32")
	w.fn("gen_drop", []string{"T"}, "i32", "T")
	w.fn("drop", []string{"T"}, "()", "T")
	w.fn("unused_locals", nil, "i32", "i32")
	w.fn("switch", nil, "i32", "i32")
	return w
}

// foreignFn declares `fn name(inputs) -> output` in an `extern` block with
// ABI abi.
func (w *world) foreignFn(name string, abi ty.Abi, output string, inputs ...string) base.DefId {
	fm := w.tcx.CreateDef(w.root, ty.DefPathData{Kind: ty.DPForeignMod}, middle.DefData{Kind: base.DefForeignMod})
	d := w.def(fm, ty.DPValueNs, name, base.DefFn)
	w.params = map[string]*ty.Ty{}
	var in []*ty.Ty
	for _, s := range inputs {
		in = append(in, w.ty(s))
	}
	w.sigs[d] = ty.NewFnSig(in, w.ty(output), false, ty.Unsafe, abi)
	w.typeOf[d] = ty.NewFnDef(d, ty.GenericArgs{})
	return d
}

// cfgCase is one golden test: testdata/cfg/<name>.{before,after}.mir were
// dumped by rustc around pass p, run in phase.
type cfgCase struct {
	name  string
	panic session.PanicStrategy
	phase mir.MirPhase
	p     *pass
	// constDebug names the debuginfo entries the pass turns into
	// constants. The MIR parser drops `debug x => const ...` lines, so they
	// are checked here and then removed before comparing.
	constDebug []string
}

var cfgCases = []cfgCase{
	// SimplifyCfg on built MIR: goto chains, merges, dead blocks; switch
	// reads are preserved. (Built MIR with falseEdge/falseUnwind is not
	// comparable: this MIR has plain gotos there, which SimplifyCfg merges.)
	{"simplify_cfg_initial_with_drop", session.PanicUnwind, mir.PhaseBuilt, passSimplifyCfgInitial, nil},
	{"simplify_cfg_post_analysis_unused", session.PanicUnwind, mir.PhaseAnalysisInitial, passSimplifyCfgPostAnalysis, nil},
	{"simplify_cfg_post_analysis_chain", session.PanicUnwind, mir.PhaseAnalysisInitial, passSimplifyCfgPostAnalysis, nil},
	{"simplify_cfg_post_analysis_chain_abort", session.PanicAbort, mir.PhaseAnalysisInitial, passSimplifyCfgPostAnalysis, nil},
	// SimplifyCfg on runtime MIR (-Copt-level=2).
	{"simplify_cfg_final_chain_o2", session.PanicUnwind, mir.PhaseRuntimePostCleanup, passSimplifyCfgFinal, nil},
	{"simplify_cfg_final_gen_drop", session.PanicUnwind, mir.PhaseRuntimePostCleanup, passSimplifyCfgFinal, nil},
	// AbortUnwindingCalls with panic=unwind: nounwind callees (rustc_nounwind,
	// extern "C") lose unwind edges; extern "C" bodies terminate.
	{"abort_unwinding_calls_unwind_calls_drop", session.PanicUnwind, mir.PhaseAnalysisPostCleanup, passAbortUnwindingCalls, nil},
	{"abort_unwinding_calls_unwind_ext", session.PanicUnwind, mir.PhaseAnalysisPostCleanup, passAbortUnwindingCalls, nil},
	{"abort_unwinding_calls_unwind_calls", session.PanicUnwind, mir.PhaseAnalysisPostCleanup, passAbortUnwindingCalls, nil},
	// AbortUnwindingCalls with panic=abort: only C-unwind foreign calls keep
	// an unwind action; cleanup blocks are removed.
	{"abort_unwinding_calls_abort_calls", session.PanicAbort, mir.PhaseAnalysisPostCleanup, passAbortUnwindingCalls, nil},
	{"abort_unwinding_calls_abort_calls_drop", session.PanicAbort, mir.PhaseAnalysisPostCleanup, passAbortUnwindingCalls, nil},
	{"abort_unwinding_calls_abort_with_drop", session.PanicAbort, mir.PhaseAnalysisPostCleanup, passAbortUnwindingCalls, nil},
	{"abort_unwinding_calls_abort_ext", session.PanicAbort, mir.PhaseAnalysisPostCleanup, passAbortUnwindingCalls, nil},
	{"abort_unwinding_calls_abort_fptr", session.PanicAbort, mir.PhaseAnalysisPostCleanup, passAbortUnwindingCalls, nil},
	{"remove_noop_landing_pads_with_drop", session.PanicUnwind, mir.PhaseAnalysisInitial, passRemoveNoopLandingPads, nil},
	{"remove_noop_landing_pads_calls", session.PanicUnwind, mir.PhaseAnalysisInitial, passRemoveNoopLandingPads, nil},
	{"remove_noop_landing_pads_unused", session.PanicUnwind, mir.PhaseAnalysisInitial, passRemoveNoopLandingPads, nil},
	{"add_call_guards_chain", session.PanicAbort, mir.PhaseAnalysisPostCleanup, passCriticalCallEdges, nil},
	{"add_call_guards_with_drop_unwind", session.PanicUnwind, mir.PhaseAnalysisPostCleanup, passCriticalCallEdges, nil},
	{"remove_zsts_zst_o2", session.PanicUnwind, mir.PhaseRuntimePostCleanup, passRemoveZsts, []string{"u", "p", "y", "t"}},
	{"remove_zsts_zst", session.PanicUnwind, mir.PhaseRuntimePostCleanup, passRemoveZsts, []string{"u", "p", "y", "t"}},
	{"remove_zsts_with_drop_o2", session.PanicUnwind, mir.PhaseRuntimePostCleanup, passRemoveZsts, nil},
	{"simplify_locals_final_unused", session.PanicUnwind, mir.PhaseRuntimePostCleanup, passSimplifyLocalsFinal, nil},
	{"simplify_locals_final_calls", session.PanicAbort, mir.PhaseRuntimePostCleanup, passSimplifyLocalsFinal, nil},
	{"simplify_locals_final_calls_drop", session.PanicUnwind, mir.PhaseRuntimePostCleanup, passSimplifyLocalsFinal, nil},
	{"remove_storage_markers_calls", session.PanicAbort, mir.PhaseRuntimePostCleanup, passRemoveStorageMarkers, nil},
	// The after-dump's `nop;` lines (rustc's FakeReads turned into nops)
	// were removed: this MIR has no FakeRead.
	{"cleanup_post_borrowck_unused", session.PanicUnwind, mir.PhaseAnalysisInitial, passCleanupPostBorrowck, nil},
}

// TestCfgPassesGolden runs each pass on rustc's before-dump and compares
// with rustc's after-dump.
func TestCfgPassesGolden(t *testing.T) {
	for _, c := range cfgCases {
		t.Run(c.name, func(t *testing.T) {
			before := readTestdata(t, "cfg/"+c.name+".before.mir")
			if !strings.Contains(before, " before "+c.p.name+"\n") {
				t.Fatalf("dump is not for pass %s", c.p.name)
			}
			w := cfgWorld(t, c.panic)
			checkPasses(t, w, before, readTestdata(t, "cfg/"+c.name+".after.mir"), func(tcx *middle.Ctxt, b *mir.Body) {
				b.Phase = c.phase
				c.p.run(tcx, b)
				var kept []mir.VarDebugInfo
				var consts []string
				for _, d := range b.VarDebugInfo {
					if d.Const != nil {
						consts = append(consts, d.Name)
					} else {
						kept = append(kept, d)
					}
				}
				if strings.Join(consts, ",") != strings.Join(c.constDebug, ",") {
					t.Errorf("constant debuginfo %v, want %v", consts, c.constDebug)
				}
				b.VarDebugInfo = kept
			})
		})
	}
}

// inPhase runs p on bodies in phase.
func inPhase(phase mir.MirPhase, p *pass) func(*middle.Ctxt, *mir.Body) {
	return func(tcx *middle.Ctxt, b *mir.Body) {
		b.Phase = phase
		p.run(tcx, b)
	}
}

// TestCfgPassesHandWritten covers behavior the rustc dumps of cfg.rs do
// not reach, on hand-written MIR.
func TestCfgPassesHandWritten(t *testing.T) {
	w := cfgWorld(t, session.PanicUnwind)
	for _, n := range []string{"rud", "sw", "dd", "mr", "ac", "lu"} {
		w.fn(n, nil, "()", "i32", "D")
	}
	w.fn("nev", nil, "!")

	// RemoveUnneededDrops: the drop of i32 becomes a goto, then SimplifyCfg
	// merges the blocks.
	checkPasses(t, w, `fn rud(_1: i32, _2: D) -> () {
    let mut _0: ();
    bb0: { drop(_1) -> [return: bb1, unwind: bb3]; }
    bb1: { drop(_2) -> [return: bb2, unwind: bb3]; }
    bb2: { return; }
    bb3 (cleanup): { resume; }
}`, `fn rud(_1: i32, _2: D) -> () {
    let mut _0: ();
    bb0: { drop(_2) -> [return: bb1, unwind: bb2]; }
    bb1: { return; }
    bb2 (cleanup): { resume; }
}`, inPhase(mir.PhaseRuntimePostCleanup, passRemoveUnneededDrops))

	// A switch with identical targets is a goto on runtime MIR only.
	sw := `fn sw(_1: i32, _2: D) -> () {
    let mut _0: ();
    bb0: { switchInt(copy _1) -> [0: bb1, otherwise: bb1]; }
    bb1: { _0 = const (); return; }
}`
	checkPasses(t, w, sw, sw, inPhase(mir.PhaseAnalysisPostCleanup, passSimplifyCfgPostAnalysis))
	checkPasses(t, w, sw, `fn sw(_1: i32, _2: D) -> () {
    let mut _0: ();
    bb0: { _0 = const (); return; }
}`, inPhase(mir.PhaseRuntimePostCleanup, passSimplifyCfgFinal))

	// remove_dead_blocks drops dead blocks and deduplicates empty
	// unreachable blocks.
	checkPasses(t, w, `fn dd(_1: i32, _2: D) -> () {
    let mut _0: ();
    bb0: { switchInt(copy _1) -> [0: bb1, 1: bb2, otherwise: bb3]; }
    bb1: { unreachable; }
    bb2: { unreachable; }
    bb3: { _0 = const (); return; }
    bb4: { return; }
}`, `fn dd(_1: i32, _2: D) -> () {
    let mut _0: ();
    bb0: { switchInt(copy _1) -> [0: bb1, 1: bb1, otherwise: bb2]; }
    bb1: { unreachable; }
    bb2: { _0 = const (); return; }
}`, inPhase(mir.PhaseRuntimePostCleanup, passSimplifyCfgFinal))

	checkPasses(t, w, `fn mr(_1: i32, _2: D) -> () {
    let mut _0: ();
    bb0: { _0 = const (); switchInt(copy _1) -> [0: bb1, otherwise: bb2]; }
    bb1: { goto -> bb3; }
    bb2: { goto -> bb3; }
    bb3: { return; }
}`, `fn mr(_1: i32, _2: D) -> () {
    let mut _0: ();
    bb0: { _0 = const (); switchInt(copy _1) -> [0: bb1, otherwise: bb2]; }
    bb1: { return; }
    bb2: { return; }
}`, inPhase(mir.PhaseRuntimePostCleanup, passMultipleReturnTerminators))

	// AddCallGuards: a call without invoke keeps its critical edge unless
	// all call edges are broken.
	ac := `fn ac(_1: i32, _2: D) -> () {
    let mut _0: ();
    let mut _3: i32;
    bb0: { switchInt(copy _1) -> [0: bb1, otherwise: bb2]; }
    bb1: { _3 = g(copy _1) -> [return: bb3, unwind continue]; }
    bb2: { goto -> bb3; }
    bb3: { _0 = const (); return; }
}`
	checkPasses(t, w, ac, ac, inPhase(mir.PhaseRuntimePostCleanup, passCriticalCallEdges))
	checkPasses(t, w, ac, `fn ac(_1: i32, _2: D) -> () {
    let mut _0: ();
    let mut _3: i32;
    bb0: { switchInt(copy _1) -> [0: bb1, otherwise: bb2]; }
    bb1: { _3 = g(copy _1) -> [return: bb4, unwind continue]; }
    bb2: { goto -> bb3; }
    bb3: { _0 = const (); return; }
    bb4: { goto -> bb3; }
}`, inPhase(mir.PhaseRuntimePostCleanup, passAllCallEdges))

	// LintAndRemoveUninhabited removes the return edge of a call whose
	// result is uninhabited.
	checkPasses(t, w, `fn lu(_1: i32, _2: D) -> () {
    let mut _0: ();
    let mut _3: !;
    let mut _4: i32;
    bb0: { _4 = g(copy _1) -> [return: bb1, unwind continue]; }
    bb1: { _3 = nev() -> [return: bb2, unwind continue]; }
    bb2: { _0 = const (); return; }
}`, `fn lu(_1: i32, _2: D) -> () {
    let mut _0: ();
    let mut _3: !;
    let mut _4: i32;
    bb0: { _4 = g(copy _1) -> [return: bb1, unwind continue]; }
    bb1: { _3 = nev() -> unwind continue; }
    bb2: { _0 = const (); return; }
}`, inPhase(mir.PhaseAnalysisInitial, passLintAndRemoveUninhabited))
}

// TestFnCanUnwind checks fn_can_unwind for both panic strategies.
func TestFnCanUnwind(t *testing.T) {
	for _, p := range []session.PanicStrategy{session.PanicUnwind, session.PanicAbort} {
		w := cfgWorld(t, p)
		unwind := p == session.PanicUnwind
		for _, c := range []struct {
			def  base.DefId
			abi  ty.Abi
			want bool
		}{
			{w.lookup("g"), ty.AbiRust, unwind},
			{w.lookup("nw"), ty.AbiRust, false},
			{w.lookup("ext"), ty.AbiC, false},
			{w.lookup("cfun"), ty.AbiC, false},
			{w.lookup("cufun"), ty.AbiCUnwind, true},
			{base.NoDef, ty.AbiRust, unwind},
			{base.NoDef, ty.AbiRustCall, unwind},
			{base.NoDef, ty.AbiCUnwind, true},
			{base.NoDef, ty.AbiSysV64Unwind, true},
			{base.NoDef, ty.AbiSysV64, false},
			{base.NoDef, ty.AbiPtxKernel, false},
		} {
			if got := fnCanUnwind(w.tcx, c.def, c.abi); got != c.want {
				t.Errorf("panic=%v: fnCanUnwind(%v, %v) = %v, want %v", p, c.def, c.abi, got, c.want)
			}
		}
	}
}
