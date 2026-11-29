package mirxform

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// passRegistry maps rustc pass names to the passes gorustc runs, for the
// per-pass differential tests. Passes rustc runs several times under one
// name (AddCallGuards, RemoveNoopLandingPads) are the same pass.
func passRegistry() map[string]*pass {
	m := map[string]*pass{}
	lists := [][]*pass{mirBuiltPasses, analysisCleanupPasses, runtimeLoweringPasses, runtimeCleanupPasses, optimizationPasses, makeShimPasses,
		{passSimplifyCfgPromoteConsts, passCtfeLimit, passMentionedItems}}
	for _, l := range lists {
		for _, p := range l {
			m[p.name] = p
		}
	}
	return m
}

// dumpPhase maps the `<phase>-<sub>` prefix of rustc dump file names to
// the phase the body is in while the passes of that group run.
var dumpPhase = map[string]mir.MirPhase{
	"1-1": mir.PhaseBuilt, "2-1": mir.PhaseAnalysisInitial, "2-2": mir.PhaseAnalysisPostCleanup,
	"3-1": mir.PhaseRuntimeInitial, "3-2": mir.PhaseRuntimePostCleanup, "3-3": mir.PhaseRuntimeOptimized,
}

var dumpName = regexp.MustCompile(`^[^.]+\.([^.]+)\.(\d-\d)-(\d+)\.([^.]+)\.before\.mir$`)

// diffDumpsPerPass runs, for every `<pass>.before.mir` rustc dump in dir
// whose pass gorustc runs, gorustc's pass on rustc's input and compares the
// result with rustc's `<pass>.after.mir`. It returns the number of passes
// compared.
func diffDumpsPerPass(t *testing.T, w *world, dir string) int {
	t.Helper()
	reg := passRegistry()
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, f := range files {
		m := dumpName.FindStringSubmatch(f.Name())
		if m == nil {
			continue
		}
		p := reg[m[4]]
		if p == nil {
			continue
		}
		t.Run(m[1]+"/"+m[2]+"-"+m[3]+"-"+m[4], func(t *testing.T) {
			before := readDump(t, filepath.Join(dir, f.Name()))
			if reason := unrepresentableInput(before); reason != "" {
				t.Skip(reason)
			}
			after := readDump(t, filepath.Join(dir, strings.TrimSuffix(f.Name(), "before.mir")+"after.mir"))
			b := w.parseMirBody(before)
			b.Phase = dumpPhase[m[2]]
			p.run(w.tcx, b)
			checkBodyNoNops(t, w, b, after)
		})
		n++
	}
	return n
}

// unrepresentableInput says why a rustc dump cannot be the input of a
// per-pass comparison: it contains borrowck-only false edges (this MIR
// builds plain gotos, so SimplifyCfg merges blocks rustc cannot), or code
// inserted by UB-check passes gorustc does not run.
func unrepresentableInput(src string) string {
	switch {
	case strings.Contains(src, "falseEdge") || strings.Contains(src, "falseUnwind"):
		return "input has falseEdge/falseUnwind terminators, which this MIR does not have"
	case strings.Contains(src, "misaligned pointer dereference") || strings.Contains(src, "null pointer dereference"):
		return "input has CheckAlignment/CheckNull assertions, which gorustc does not insert"
	}
	return ""
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// rustcNops matches the `nop` statements rustc's CleanupPostBorrowck
// leaves in place of FakeReads, which this MIR never has; rustc's next
// SimplifyCfg removes them.
var rustcNops = regexp.MustCompile(`(?m)^\s*nop;\n`)

// checkBodyNoNops is checkBody ignoring `nop` statements on both sides
// (rustc's dumps have some gorustc never creates, see rustcNops).
func checkBodyNoNops(t *testing.T, w *world, b *mir.Body, want string) {
	t.Helper()
	got := rustcNops.ReplaceAllString(w.printMir(b), "")
	exp := w.printMir(w.parseMirBody(want))
	if got != exp {
		t.Errorf("MIR mismatch\n--- got\n%s--- want\n%s--- diff\n%s", got, exp, lineDiff(exp, got))
	}
}

// readDump reads a rustc dump normalized for the statements gorustc
// omits.
func readDump(t *testing.T, path string) string {
	return rustcNops.ReplaceAllString(readFile(t, path), "")
}

// providePipeline registers this package's MIR providers on w's
// compilation, with mir_built served from rustc's `built` dump of def.
func providePipeline(w *world, built map[base.DefId]string) {
	tcx := w.tcx
	middle.MirBuiltQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *mir.Steal[mir.Body] {
		src, ok := built[d]
		if !ok {
			base.Bugf("test: no built MIR for %v", d)
		}
		return mir.NewSteal(w.parseMirBody(src))
	})
	middle.MirPromotedQuery.ProvideFor(tcx, mirPromotedProvider)
	middle.MirConstQualifQuery.ProvideFor(tcx, mirConstQualifProvider)
	middle.MirDropsElaboratedAndConstCheckedQuery.ProvideFor(tcx, mirDropsElaboratedProvider)
	middle.MirForCtfeQuery.ProvideFor(tcx, mirForCtfeProvider)
	middle.OptimizedMirQuery.ProvideFor(tcx, optimizedMirProvider)
	middle.PromotedMirQuery.ProvideFor(tcx, promotedMirProvider)
	middle.MirShimsQuery.ProvideFor(tcx, mirShimsProvider)
}

// TestPipelinePerPass is the per-pass differential test on the full
// rustc dump set of one function.
func TestPipelinePerPass(t *testing.T) {
	w := partialMoveWorld(t)
	if n := diffDumpsPerPass(t, w, "testdata/pipeline/partial_move"); n < 15 {
		t.Errorf("only %d passes compared", n)
	}
}

// rustcDump is one file of a rustc `-Zdump-mir` run.
type rustcDump struct {
	group, pass, dis, path string
	num                    int
}

// rustcDumps returns the dumps of body prefix (e.g. "t.f" or
// "t.f-promoted[0]") in dir, in the order rustc wrote them.
func rustcDumps(t *testing.T, dir, prefix string) []rustcDump {
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`^` + regexp.QuoteMeta(prefix) + `\.(\d-\d)-(\d+)\.([^.]+)\.(before|after)\.mir$`)
	var out []rustcDump
	for _, e := range files {
		if m := re.FindStringSubmatch(e.Name()); m != nil {
			n, _ := strconv.Atoi(m[2])
			out = append(out, rustcDump{group: m[1], num: n, pass: m[3], dis: m[4], path: filepath.Join(dir, e.Name())})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.group != b.group {
			return a.group < b.group
		}
		if a.num != b.num {
			return a.num < b.num
		}
		return a.dis == "before" && b.dis == "after"
	})
	return out
}

// pipelineDiff compares the dump stream of gorustc's pipeline for one
// body with rustc's dumps of the same body. gorustc's i-th dump is
// matched with the next rustc dump of the same pass, disambiguator and
// phase group. The two pipelines stay in sync as long as every pass rustc
// runs and gorustc does not left the body unchanged (its before and after
// dumps print the same) and every pass gorustc runs and rustc does not
// left it unchanged too; dumps are compared only while in sync.
type pipelineDiff struct {
	t        *testing.T
	w        *world
	rustc    []rustcDump
	next     int
	inSync   bool
	desync   string // why the pipelines went out of sync
	compared []string
	lastOurs string
}

func (d *pipelineDiff) text(path string) string {
	return d.w.printMir(d.w.parseMirBody(readDump(d.t, path)))
}

func (d *pipelineDiff) observe(pass, dis string, b *mir.Body) {
	t := d.t
	ours := rustcNops.ReplaceAllString(d.w.printMir(b), "")
	group := ""
	for k, v := range dumpPhase {
		if v == b.Phase {
			group = k
		}
	}
	if dis == "after" && pass == b.Phase.Name() {
		// A phase-change dump starts a new group (rustc numbers it 000).
		if d.inSync {
			d.compare(group, pass, dis, ours)
		}
		d.lastOurs = ours
		return
	}
	k := d.next
	for k < len(d.rustc) && !(d.rustc[k].pass == pass && d.rustc[k].dis == dis && d.rustc[k].group == group) {
		k++
	}
	if k == len(d.rustc) {
		// A pass rustc did not run here: in sync only if it changed nothing.
		if dis == "after" && ours != d.lastOurs && d.inSync {
			d.inSync, d.desync = false, "gorustc-only pass "+pass+" changed the body"
		}
		d.lastOurs = ours
		return
	}
	for i := d.next; i < k; i++ {
		r := d.rustc[i]
		if r.dis == "before" && i+1 < k && d.rustc[i+1].pass == r.pass && d.rustc[i+1].dis == "after" {
			before, after := readDump(t, r.path), readDump(t, d.rustc[i+1].path)
			if d.inSync && (unrepresentableInput(before) != "" || unrepresentableInput(after) != "" || d.text(r.path) != d.text(d.rustc[i+1].path)) {
				d.inSync, d.desync = false, "rustc-only pass "+r.group+"."+r.pass+" changed the body"
			}
		}
	}
	d.next = k + 1
	if d.inSync {
		d.compare(group, pass, dis, ours)
	}
	d.lastOurs = ours
}

func (d *pipelineDiff) compare(group, pass, dis, ours string) {
	var r *rustcDump
	for i := range d.rustc {
		x := &d.rustc[i]
		if x.group == group && x.pass == pass && x.dis == dis {
			r = x
		}
	}
	if r == nil || unrepresentableInput(readDump(d.t, r.path)) != "" {
		return
	}
	want := d.text(r.path)
	d.compared = append(d.compared, group+"."+pass+"."+dis)
	if ours != want {
		d.t.Errorf("%s %s.%s: MIR mismatch\n%s", group, pass, dis, lineDiff(want, ours))
		d.inSync, d.desync = false, "mismatch"
	}
}

// TestPipelineEndToEnd runs the pipeline from rustc's built MIR with the
// dump hook and compares every dump point with rustc's dumps while the two
// pipelines are in sync (see pipelineDiff), then checks the memoized
// optimized body.
func TestPipelineEndToEnd(t *testing.T) {
	dir := "testdata/pipeline/partial_move"
	w := partialMoveWorld(t)
	f := w.lookup("f")
	providePipeline(w, map[base.DefId]string{f: readFile(t, filepath.Join(dir, "t.f.1-1-000.built.after.mir"))})
	d := &pipelineDiff{t: t, w: w, rustc: rustcDumps(t, dir, "t.f"), inSync: true}
	DumpPipeline(w.tcx, f, d.observe)
	if len(d.compared) < 40 {
		t.Errorf("only %d dump points compared: %v", len(d.compared), d.compared)
	}
	t.Logf("compared %d dump points; %s", len(d.compared), d.desync)
	opt := w.tcx.OptimizedMir(f)
	if opt.Phase != mir.PhaseRuntimeOptimized {
		t.Errorf("optimized_mir phase %s", opt.Phase.Name())
	}
	for _, bd := range opt.BasicBlocks.All() {
		for _, s := range bd.Statements {
			if s.Kind == mir.StmtStorageLive || s.Kind == mir.StmtStorageDead {
				t.Errorf("storage marker left in optimized MIR")
			}
		}
	}
	validateBody(w.tcx, opt, "test")
}

// TestPipelinePanicAbort checks the runtime pipeline under panic=abort:
// no cleanup blocks survive and every unwind action is unreachable.
func TestPipelinePanicAbort(t *testing.T) {
	dir := "testdata/pipeline/partial_move"
	w := newWorld(t, session.PanicAbort)
	w.tupleStruct("S", nil, "i32")
	w.dropImpl("S")
	w.structDef("P", nil, field{"a", "S"}, field{"b", "S"})
	f := w.fn("f", nil, "()", "bool")
	providePipeline(w, map[base.DefId]string{f: readFile(t, filepath.Join(dir, "t.f.1-1-000.built.after.mir"))})
	opt := w.tcx.OptimizedMir(f)
	for i, bd := range opt.BasicBlocks.All() {
		if bd.IsCleanup {
			t.Errorf("bb%d is a cleanup block under panic=abort", i)
		}
		if u := mir.Unwind(bd.Term()); u != nil && u.Kind != mir.UnwindUnreachable {
			t.Errorf("bb%d: unwind action %v under panic=abort", i, u.Kind)
		}
	}
	validateBody(w.tcx, opt, "test")
}

// TestShimPipeline runs mir_shims for `drop_glue::<S>` with the dump hook
// and compares the dump points rustc also has (InstSimplify-before-inline
// is not run by gorustc, so the comparison stops before it).
func TestShimPipeline(t *testing.T) {
	dir := "testdata/pipeline/drop_glue_s"
	w := partialMoveWorld(t)
	providePipeline(w, nil)
	k := ty.InstanceKind{Tag: ty.InstDropGlue, Def: w.lookup("drop_glue"), Ty: w.ty("S")}
	seen := 0
	DumpShim(w.tcx, k, func(pass, dis string, b *mir.Body) {
		if pass != "SimplifyCfg-make_shim" {
			return
		}
		seen++
		path := filepath.Join(dir, "core.ptr-drop_glue.S.1-1-003.SimplifyCfg-make_shim."+dis+".mir")
		checkBodyNoNops(t, w, b, readDump(t, path))
	})
	if seen != 2 {
		t.Errorf("SimplifyCfg-make_shim dumped %d times", seen)
	}
	b := w.tcx.MirShims(k)
	if b.Phase != mir.PhaseRuntimeOptimized {
		t.Errorf("shim phase %s", b.Phase.Name())
	}
	validateBody(w.tcx, b, "test")
}

// enumLoopBoxWorld declares the items of
// testdata/pipeline/enum_loop_box/t.rs.
func enumLoopBoxWorld(t *testing.T, p session.PanicStrategy) *world {
	w := newWorld(t, p)
	w.tupleStruct("S", nil, "i32")
	w.dropImpl("S")
	w.dropImpl("Box")
	w.enumDef("E", nil, tupleVariant("A", "S"), tupleVariant("B", "u8"), tupleVariant("C"))
	w.fn("g", nil, "i32", "&i32")
	w.fn("h", nil, "i32", "E", "Box<S>", "u32")
	return w
}

// TestPipelinePerPassEnumLoopBox is the per-pass differential test for a
// body with a loop, overflow checks, a promoted constant, an enum match
// with a partial move and a move out of a Box (and for its promoted).
func TestPipelinePerPassEnumLoopBox(t *testing.T) {
	w := enumLoopBoxWorld(t, session.PanicUnwind)
	if n := diffDumpsPerPass(t, w, "testdata/pipeline/enum_loop_box"); n < 30 {
		t.Errorf("only %d passes compared", n)
	}
}

// TestPipelineFromAnalysis runs gorustc's pipeline from rustc's
// `analysis` dumps of h and of its promoted (rustc's built MIR has false
// edges, so the built-to-analysis part is covered per pass) and compares
// every dump point while in sync.
func TestPipelineFromAnalysis(t *testing.T) {
	dir := "testdata/pipeline/enum_loop_box"
	w := enumLoopBoxWorld(t, session.PanicUnwind)
	providePipeline(w, nil)
	for _, tc := range []struct {
		prefix, start string
		min           int
	}{
		{"t.h", "t.h.2-1-000.analysis.after.mir", 30},
		{"t.h-promoted[0]", "t.h-promoted[0].2-1-000.ImpossibleClauses.before.mir", 15},
	} {
		t.Run(tc.prefix, func(t *testing.T) {
			d := &pipelineDiff{t: t, w: w, rustc: rustcDumps(t, dir, tc.prefix), inSync: true}
			for i, r := range d.rustc {
				if filepath.Base(r.path) == tc.start {
					d.next = i
				}
			}
			b := w.parseMirBody(readDump(t, filepath.Join(dir, tc.start)))
			b.Phase = mir.PhaseAnalysisInitial
			p := &pipeline{tcx: w.tcx, dump: d.observe}
			p.runAnalysisToRuntimePasses(b)
			if !b.Source.Promoted.IsSome() {
				p.optimizeElaborated(b)
			}
			if len(d.compared) < tc.min {
				t.Errorf("only %d dump points compared: %v", len(d.compared), d.compared)
			}
			t.Logf("compared %d dump points; %s", len(d.compared), d.desync)
			validateBody(w.tcx, b, "test")
		})
	}
}
