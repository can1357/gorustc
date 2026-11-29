package mirxform

import (
	"os"
	"path/filepath"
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

// Tests of the passes of instsimplify.go, simplify_branches.go,
// unreachable_prop.go, unreachable_enum_branching.go, match_branches.go,
// early_otherwise_branch.go, simplify_comparison_integral.go,
// prettify.go and check_{pointers,alignment,null,enums}.go. Goldens are
// rustc dumps under testdata/opt/<pass>/<fn>.{before,after}.mir of the
// functions of testdata/opt/branch_passes.rs, dumped with
//
//	rustc -O -Zub-checks=no -Zmir-enable-passes=+ReorderBasicBlocks,+ReorderLocals -Zdump-mir=<pass>
//	rustc -Copt-level=0 -Zub-checks=yes -Zdump-mir=CheckAlignment|CheckNull|CheckEnums

// branchWorld declares the items of testdata/opt/branch_passes.rs.
func branchWorld(t *testing.T, p session.PanicStrategy) *world {
	w := newWorld(t, p)
	middle.AttrsQuery.ProvideFor(w.tcx, func(*middle.Ctxt, base.DefId) []*syntax.Attribute { return nil })
	middle.CheckValidityRequirementQuery.ProvideFor(w.tcx, func(tcx *middle.Ctxt, k middle.ValidityRequirementKey) middle.ValidityRequirementResult {
		l, err := tcx.LayoutOf(k.Env, k.Ty)
		if err != nil {
			return middle.ValidityRequirementResult{Err: err}
		}
		ok := !l.Uninhabited
		if k.Kind != middle.ValidityInhabited {
			// References are never null.
			ok = ok && k.Ty.Kind() != ty.Ref
		}
		return middle.ValidityRequirementResult{OK: ok}
	})
	w.enumDef("E", nil, tupleVariant("A"), tupleVariant("B"), tupleVariant("C"))
	w.enumDef("Void", nil)
	w.enumDef("WV", nil, tupleVariant("A", "i32"), tupleVariant("B", "Void"), tupleVariant("C"))
	w.copyAdts[w.enumDef("F", nil, tupleVariant("X"), tupleVariant("Y", "u8"), tupleVariant("Z")).Did] = true
	w.enumDef("O2", []string{"T"}, tupleVariant("Some", "T"), tupleVariant("None"), tupleVariant("Other"))
	w.enumDef("N2", nil, tupleVariant("A", "u32", "bool"), tupleVariant("B"))
	w.constItem("VOIDZ", "Void")
	w.enumDef("Option2", []string{"T"}, tupleVariant("Some", "T"), tupleVariant("None"), tupleVariant("Other"))
	w.fn("precondition_check", nil, "()")
	w.fn("g", nil, "u8", "u8")
	w.setLang("maybe_uninit", w.adt("MaybeUninit", ty.AdtUnion, []string{"T"}, variantSpec{name: "MaybeUninit", brace: true, fields: []field{{"value", "ManuallyDrop<T>"}}}).Did)
	for _, n := range []string{"f1", "f2", "f3"} {
		w.fn(n, nil, "i32")
	}
	w.setLang("panic_impl", w.fn("panic_impl", nil, "()"))
	w.trait("Clone", nil, "clone(&Self) -> Self")
	w.setLang("clone_fn", w.lookup("Clone::clone"))
	for _, c := range []struct{ name, lang string }{{"SIZE", "mem_size_const"}, {"ALIGN", "mem_align_const"}} {
		d := w.def(w.root, ty.DPValueNs, c.name, base.DefConst)
		w.setGenerics(d, base.NoDef, "T")
		w.typeOf[d] = ty.Types.Usize
		w.params = map[string]*ty.Ty{}
		w.setLang(c.lang, d)
	}
	w.intrinsic("size_of_val", []string{"T"}, "usize", "*const T")
	w.intrinsic("align_of_val", []string{"T"}, "usize", "*const T")
	w.intrinsic("raw_eq", []string{"T"}, "bool", "&T", "&T")
	w.intrinsic("assert_inhabited", []string{"T"}, "()")
	w.intrinsic("assert_zero_valid", []string{"T"}, "()")
	w.intrinsic("transmute", []string{"T", "U"}, "U", "T")
	return w
}

// sizedTypeProperty matches the SizedTypeProperties lang item constants,
// which the MIR parser reads as the world's generic SIZE / ALIGN consts.
var sizedTypeProperty = regexp.MustCompile(`<([^<>]+(?:<[^<>]*>)?) as std::mem::SizedTypeProperties>::(SIZE|ALIGN)`)

// enumConstF matches the fieldless F constants of mb_copy3.
var enumConstF = regexp.MustCompile(`const (F::[XZ])\b`)

// rewriteBranchDump rewrites rustc syntax the MIR parser does not read:
// the SizedTypeProperties constants, `const ZeroSized: Void` (read as the
// world's VOIDZ constant: the passes never look at its value), and the
// constant item C of scc (replaced by its value: the world cannot
// evaluate constant items), and the enum constants `const F::X` of
// mb_copy3 (read as the equivalent aggregates).
func rewriteBranchDump(s string) string {
	s = sizedTypeProperty.ReplaceAllString(s, "$2::<$1>")
	s = enumConstF.ReplaceAllString(s, "$1")
	s = strings.ReplaceAll(s, "const ZeroSized: Void", "const VOIDZ")
	return strings.ReplaceAll(s, "= const C;", "= const false;")
}

// dumpHeader matches the signature line of a MIR dump.
var dumpHeader = regexp.MustCompile(`(?m)^(?:unsafe )?fn (\w+)\((.*)\) -> (.*) \{$`)

// declareDumpedFn declares the function whose body the dump src holds,
// with the signature of its header.
func declareDumpedFn(t *testing.T, w *world, src string) {
	m := dumpHeader.FindStringSubmatch(src)
	if m == nil {
		t.Fatal("no fn header in dump")
	}
	var inputs []string
	for _, a := range splitTopLevel(m[2]) {
		_, ty, _ := strings.Cut(a, ": ")
		inputs = append(inputs, ty)
	}
	w.fn(m[1], nil, m[3], inputs...)
}

// branchPasses are the passes with goldens under testdata/opt.
var branchPasses = []*pass{
	passInstSimplifyBeforeInline,
	passInstSimplifyAfterSimplifyCfg,
	passSimplifyConstConditionAfterInstSimplify,
	passSimplifyConstConditionAfterConstProp,
	passSimplifyConstConditionFinal,
	passUnreachablePropagation,
	passUnreachableEnumBranching,
	passMatchBranchSimplification,
	passEarlyOtherwiseBranch,
	passSimplifyComparisonIntegral,
	passReorderBasicBlocks,
	passReorderLocals,
	passCheckAlignment,
	passCheckNull,
	passCheckEnums,
}

// TestBranchPassesGolden runs each pass on rustc's before-dumps and
// compares with rustc's after-dumps.
func TestBranchPassesGolden(t *testing.T) {
	n := 0
	for _, p := range branchPasses {
		dir := filepath.Join("testdata", "opt", p.name)
		files, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			fn, ok := strings.CutSuffix(f.Name(), ".before.mir")
			if !ok {
				continue
			}
			n++
			t.Run(p.name+"/"+fn, func(t *testing.T) {
				before := rewriteBranchDump(readFile(t, filepath.Join(dir, f.Name())))
				after := rewriteBranchDump(readFile(t, filepath.Join(dir, fn+".after.mir")))
				if !strings.Contains(before, " before "+p.name+"\n") {
					t.Fatalf("dump is not for pass %s", p.name)
				}
				w := branchWorld(t, session.PanicUnwind)
				declareDumpedFn(t, w, before)
				checkPasses(t, w, before, after, func(tcx *middle.Ctxt, b *mir.Body) {
					b.Phase = mir.PhaseRuntimePostCleanup
					p.run(tcx, b)
					validateBody(tcx, b, "after "+p.name)
				})
			})
		}
	}
	if n < 30 {
		t.Errorf("only %d goldens", n)
	}
}

// TestBranchPassesHandWritten covers behavior the rustc dumps do not
// reach, on hand-written MIR.
func TestBranchPassesHandWritten(t *testing.T) {
	cases := []struct {
		name          string
		p             *pass
		before, after string
	}{
		{
			// `assume` and SwitchInt reading the place the previous
			// statement assigned a constant to; a false assume makes the
			// block unreachable.
			"assume_place_const", passSimplifyConstConditionFinal, `
fn hw(_1: i32) -> i32 {
    let mut _0: i32;
    let mut _2: bool;
    let mut _3: i32;

    bb0: {
        _2 = const true;
        assume(copy _2);
        _3 = const 1_i32;
        switchInt(copy _3) -> [1: bb1, otherwise: bb2];
    }

    bb1: {
        _2 = const false;
        assume(move _2);
        _0 = copy _1;
        return;
    }

    bb2: {
        _0 = const 0_i32;
        return;
    }
}
`, `
fn hw(_1: i32) -> i32 {
    let mut _0: i32;
    let mut _2: bool;
    let mut _3: i32;

    bb0: {
        _2 = const true;
        nop;
        _3 = const 1_i32;
        goto -> bb1;
    }

    bb1: {
        unreachable;
    }

    bb2: {
        _0 = const 0_i32;
        return;
    }
}
`,
		},
		{
			// Calls of nounwind functions; switch values jumping to
			// otherwise.
			"nounwind_dup_switch", passInstSimplifyAfterSimplifyCfg, `
fn hw(_1: i32) -> i32 {
    let mut _0: i32;

    bb0: {
        _0 = nw() -> [return: bb1, unwind continue];
    }

    bb1: {
        switchInt(copy _1) -> [0: bb2, 1: bb3, otherwise: bb2];
    }

    bb2: {
        return;
    }

    bb3: {
        _0 = const 1_i32;
        return;
    }
}
`, `
fn hw(_1: i32) -> i32 {
    let mut _0: i32;

    bb0: {
        _0 = nw() -> [return: bb1, unwind unreachable];
    }

    bb1: {
        switchInt(copy _1) -> [1: bb3, otherwise: bb2];
    }

    bb2: {
        return;
    }

    bb3: {
        _0 = const 1_i32;
        return;
    }
}
`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := branchWorld(t, session.PanicUnwind)
			nw := w.fn("nw", nil, "i32")
			w.attrs[nw] = &middle.CodegenFnAttrs{Flags: middle.AttrNeverUnwind}
			declareDumpedFn(t, w, c.before)
			checkPasses(t, w, c.before, c.after, inPhase(mir.PhaseRuntimePostCleanup, c.p))
		})
	}
}
