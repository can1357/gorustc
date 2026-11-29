package mirxform

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// Golden tests of the passes of ssa.go, copy_prop.go, ref_prop.go,
// single_use_consts.go, ssa_range_prop.go, sroa.go,
// dead_store_elimination.go and gvn*.go. Goldens are rustc dumps
// (`rustc -O -Zub-checks=no -Cpanic=abort -Zdump-mir=<pass>`) of
// testdata/opt/ssa_passes.rs, under testdata/opt/<pass>/<fn>.{before,after}.mir.

// ssaWorld declares the items of testdata/opt/ssa_passes.rs in a crate
// built with -Copt-level=2 and panic=abort.
func ssaWorld(t *testing.T) *world {
	w := newWorld(t, session.PanicAbort)
	w.tcx.Crate(w.krate).OptLevel = 2
	w.structDef("P", nil, field{"a", "u32"}, field{"b", "u32"})
	w.structDef("Q", nil, field{"p", "P"}, field{"c", "u64"})
	w.adt("U", ty.AdtUnion, nil, variantSpec{name: "U", brace: true, fields: []field{{"a", "u32"}, {"b", "f32"}}})
	w.tupleStruct("W", nil, "u32")
	w.enumDef("E", nil, tupleVariant("A", "u32"), tupleVariant("B", "u8", "u8"), tupleVariant("C"))
	w.fn("opaque", []string{"T"}, "T", "T")
	w.fn("sink", nil, "()", "u32")
	k := w.constItem("K", "u32")
	// `const K: u32 = 7` resolves to itself and evaluates to 7.
	middle.ResolveInstanceRawQuery.ProvideFor(w.tcx, func(_ *middle.Ctxt, in middle.InstanceInput) middle.ResolveInstanceResult {
		return middle.ResolveInstanceResult{Instance: ty.Instance{Def: ty.Item(in.Def), Args: in.Args}, OK: true}
	})
	middle.EvalToConstValueRawQuery.ProvideFor(w.tcx, func(_ *middle.Ctxt, key mir.GlobalIdInEnv) mir.EvalToConstValueResult {
		if key.Id.Instance.Def.DefId() != k {
			base.Bugf("world: no constant value for %v", key.Id)
		}
		return mir.EvalToConstValueResult{Value: mir.ScalarValue(mir.ScalarFromUint(base.U128From64(7), 4))}
	})
	w.intrinsic("assume", nil, "()", "bool")
	w.setLang("coerce_unsized", w.trait("CoerceUnsized", []string{"U"}))
	// The unsizing casts of the goldens are valid.
	middle.EvaluateObligationQuery.ProvideFor(w.tcx, func(*middle.Ctxt, middle.PredicateInput) middle.EvaluateObligationResult {
		return middle.EvaluateObligationResult{Result: middle.EvaluatedToOk}
	})
	for _, s := range []struct {
		name, out string
		in        []string
	}{
		{"cp_chain", "u32", []string{"u32"}},
		{"get_offset_len_noubcheck", "*const [u8]", []string{"*const [u8]", "usize", "usize"}},
		{"cp_struct", "P", []string{"P"}},
		{"cp_ret", "u32", []string{"u32"}},
		{"rp_deref", "u32", []string{"u32"}},
		{"rp_mut", "u32", []string{"u32"}},
		{"rp_field", "u64", []string{"&Q"}},
		{"rp_ptr", "u32", []string{"&mut [u32; 4]"}},
		{"suc_if", "u32", []string{"u32"}},
		{"suc_match", "u32", []string{"u32"}},
		{"sroa_tuple", "u64", []string{"u32", "u64"}},
		{"sroa_struct", "u32", []string{"u32", "u32"}},
		{"sroa_const", "u32", nil},
		{"sroa_escape", "u32", []string{"u32"}},
		{"dse_simple", "u32", []string{"u32"}},
		{"dse_blocks", "u32", []string{"bool", "u32"}},
		{"dse_call", "P", []string{"P"}},
		{"gvn_repeat", "u32", []string{"u32", "u32"}},
		{"gvn_consts", "u32", nil},
		{"gvn_overflow", "(u8, bool)", []string{"u8"}},
		{"gvn_enum", "u32", []string{"u32"}},
		{"gvn_deref", "u32", []string{"&u32"}},
		{"gvn_slice", "usize", []string{"&[u8]"}},
		{"gvn_array", "[u32; 6]", nil},
		{"gvn_casts", "u64", []string{"u8"}},
		{"gvn_str", "u8", nil},
		{"gvn_aggr", "P", []string{"P"}},
		{"gvn_cmp", "bool", []string{"u32"}},
		{"gvn_ptrmeta", "usize", []string{"&[u8; 4]"}},
		{"gvn_bool", "bool", []string{"bool"}},
		{"gvn_float", "f64", []string{"f64"}},
		{"srp_if", "u32", []string{"u32"}},
		{"srp_switch", "u8", []string{"u8"}},
		{"srp_assume", "bool", []string{"bool"}},
		{"sd_tiny", "u32", []string{"u32", "u32"}},
		// testdata/opt/gvn_passes.rs
		{"g2_array_copy", "u32", []string{"&[u32; 4]"}},
		{"g2_char", "u32", nil},
		{"g2_discr", "isize", nil},
		{"g2_div", "u32", []string{"u32"}},
		{"g2_freeze_ref", "u32", []string{"&(u32, u32)"}},
		{"g2_index", "u32", []string{"[u32; 4]"}},
		{"g2_neg", "i32", []string{"i32"}},
		{"g2_not_eq", "bool", []string{"u32", "u32"}},
		{"g2_option", "u32", []string{"u32"}},
		{"g2_ptr_cmp", "bool", []string{"*const u32", "*const u32"}},
		{"g2_repeat", "[u8; 8]", []string{"u8"}},
		{"g2_signed", "i8", nil},
		{"g2_transmute", "u32", []string{"u32"}},
		{"g2_transmute2", "i32", []string{"u32"}},
		{"g2_tuple", "(u32, u32)", []string{"u32"}},
		{"g2_union", "u32", []string{"u32"}},
		{"g2_wide", "usize", []string{"&str"}},
		{"sd_call", "u32", []string{"u32"}},
		{"sd_branch", "u32", []string{"bool", "u32"}},
	} {
		w.fn(s.name, nil, s.out, s.in...)
	}
	return w
}

var constDebugRe = regexp.MustCompile(`(?m)^\s*debug .* => const `)

// ssaGolden runs p on testdata/opt/<dir>/<name>.before.mir (in phase
// RuntimePostCleanup) and compares with the .after.mir dump. The parser
// drops `debug x => const` entries, so constant debuginfo is counted
// against the dump and then removed before comparing.
func ssaGolden(t *testing.T, dir, name string, p *pass) {
	t.Helper()
	ssaGoldenIn(t, ssaWorld(t), dir, name, p)
}

// ssaGoldenIn is ssaGolden in world w.
func ssaGoldenIn(t *testing.T, w *world, dir, name string, p *pass) {
	t.Helper()
	src := readTestdata(t, "opt/"+dir+"/"+name+".before.mir")
	want := readTestdata(t, "opt/"+dir+"/"+name+".after.mir")
	b := w.parseMirBody(src)
	b.Phase = mir.PhaseRuntimePostCleanup
	validateBody(w.tcx, b, "before "+name)
	p.run(w.tcx, b)
	validateBody(w.tcx, b, "after "+name)
	nconst := len(constDebugRe.FindAllString(want, -1)) - len(constDebugRe.FindAllString(src, -1))
	got := 0
	kept := b.VarDebugInfo[:0]
	for _, d := range b.VarDebugInfo {
		if d.Const != nil {
			got++
			continue
		}
		kept = append(kept, d)
	}
	b.VarDebugInfo = kept
	if got != nconst {
		t.Errorf("%d constant debuginfo entries, want %d", got, nconst)
	}
	checkBody(t, w, b, want)
}

// runSsaGoldens runs every golden of testdata/opt/<p.name>.
func runSsaGoldens(t *testing.T, p *pass) {
	files, err := filepath.Glob(filepath.Join("testdata", "opt", p.name, "*.before.mir"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no goldens for %s: %v", p.name, err)
	}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".before.mir")
		t.Run(name, func(t *testing.T) { ssaGolden(t, p.name, name, p) })
	}
}

func TestCopyPropGolden(t *testing.T)             { runSsaGoldens(t, passCopyProp) }
func TestReferencePropagationGolden(t *testing.T) { runSsaGoldens(t, passReferencePropagation) }
func TestSingleUseConstsGolden(t *testing.T)      { runSsaGoldens(t, passSingleUseConsts) }
func TestSsaRangePropagationGolden(t *testing.T)  { runSsaGoldens(t, passSsaRangePropagation) }
func TestSroaGolden(t *testing.T)                 { runSsaGoldens(t, passScalarReplacementOfAggregates) }
func TestDeadStoreEliminationInitialGolden(t *testing.T) {
	runSsaGoldens(t, passDeadStoreEliminationInitial)
}

// TestStripDebugInfoGolden runs StripDebugInfo with
// -Zmir-strip-debuginfo=locals-in-tiny-functions (goldens tiny_*) and
// all-locals (all_*) on testdata/opt/strip_debuginfo.rs.
func TestStripDebugInfoGolden(t *testing.T) {
	for _, c := range []struct{ name, mode string }{
		{"tiny_sd_tiny", "locals-in-tiny-functions"},
		{"tiny_sd_call", "locals-in-tiny-functions"},
		{"all_sd_branch", "all-locals"},
		{"all_sd_call", "all-locals"},
		{"all_sd_tiny", "all-locals"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := ssaWorld(t)
			w.tcx.Sess().Opts.MirOptions.MirStripDebuginfo = c.mode
			if !newPassCtx(w.tcx, w.lookup("sd_tiny")).shouldRun(passStripDebugInfo) {
				t.Fatal("StripDebugInfo disabled")
			}
			ssaGoldenIn(t, w, passStripDebugInfo.name, c.name, passStripDebugInfo)
		})
	}
}

func TestDeadStoreEliminationFinalGolden(t *testing.T) {
	runSsaGoldens(t, passDeadStoreEliminationFinal)
}
