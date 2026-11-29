package traits

import (
	"slices"
	"testing"
)

// Port of rustc_data_structures/src/obligation_forest/tests.rs.

type strObl string

func (s strObl) CacheKey() strObl { return s }

type closureProcessor struct {
	f func(o *strObl) ProcessResult[strObl, string]
}

func (closureProcessor) SkippableObligations(int, func(int) *strObl) int { return 0 }
func (closureProcessor) NeedsProcessObligation(*strObl) bool             { return true }
func (c closureProcessor) ProcessObligation(o *strObl) ProcessResult[strObl, string] {
	return c.f(o)
}
func (closureProcessor) ProcessBackedge([]*strObl) (string, bool) { return "", false }

func chg(cs ...strObl) ProcessResult[strObl, string] {
	return ProcessResult[strObl, string]{Kind: ProcessChanged, Children: cs}
}

var unchanged = ProcessResult[strObl, string]{Kind: ProcessUnchanged}

func perr(e string) ProcessResult[strObl, string] {
	return ProcessResult[strObl, string]{Kind: ProcessError, Err: e}
}

func newTestForest() *ObligationForest[strObl, strObl] {
	f := NewObligationForest[strObl, strObl]()
	f.RecordCompleted = true
	return f
}

func process(t *testing.T, f *ObligationForest[strObl, strObl], m map[strObl]ProcessResult[strObl, string]) ([]strObl, []ForestError[strObl, string]) {
	t.Helper()
	out := ProcessObligations(f, closureProcessor{func(o *strObl) ProcessResult[strObl, string] {
		r, ok := m[*o]
		if !ok {
			t.Fatalf("unexpected obligation %q", *o)
		}
		return r
	}})
	c := slices.Clone(out.Completed)
	slices.Sort(c)
	return c, out.Errors
}

func eqObls(t *testing.T, got []strObl, want ...strObl) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func eqErrs(t *testing.T, got []ForestError[strObl, string], want ...ForestError[strObl, string]) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got errors %v, want %v", got, want)
	}
	for i := range got {
		if got[i].Err != want[i].Err || !slices.Equal(got[i].Backtrace, want[i].Backtrace) {
			t.Fatalf("got errors %v, want %v", got, want)
		}
	}
}

func ferr(e string, bt ...strObl) ForestError[strObl, string] {
	return ForestError[strObl, string]{Err: e, Backtrace: bt}
}

func TestForestPushPop(t *testing.T) {
	f := newTestForest()
	f.RegisterObligation("A")
	f.RegisterObligation("B")
	f.RegisterObligation("C")
	ok, err := process(t, f, map[strObl]ProcessResult[strObl, string]{
		"A": chg("A.1", "A.2", "A.3"), "B": perr("B is for broken"), "C": chg(),
		"A.1": unchanged, "A.2": unchanged, "A.3": unchanged,
	})
	eqObls(t, ok, "C")
	eqErrs(t, err, ferr("B is for broken", "B"))

	f.RegisterObligation("D")
	ok, err = process(t, f, map[strObl]ProcessResult[strObl, string]{
		"A.1": unchanged, "A.2": unchanged, "A.3": chg("A.3.i"), "D": chg("D.1", "D.2"),
		"A.3.i": unchanged, "D.1": unchanged, "D.2": unchanged,
	})
	eqObls(t, ok)
	eqErrs(t, err)

	ok, err = process(t, f, map[strObl]ProcessResult[strObl, string]{
		"A.1": chg(), "A.2": perr("A is for apple"), "A.3.i": chg(),
		"D.1": chg("D.1.i"), "D.2": chg("D.2.i"), "D.1.i": unchanged, "D.2.i": unchanged,
	})
	eqObls(t, ok, "A.1", "A.3", "A.3.i")
	eqErrs(t, err, ferr("A is for apple", "A.2", "A"))

	ok, err = process(t, f, map[strObl]ProcessResult[strObl, string]{
		"D.1.i": perr("D is for dumb"), "D.2.i": chg(),
	})
	eqObls(t, ok, "D.2", "D.2.i")
	eqErrs(t, err, ferr("D is for dumb", "D.1.i", "D.1", "D"))
}

func TestForestSuccessInGrandchildren(t *testing.T) {
	f := newTestForest()
	f.RegisterObligation("A")
	ok, err := process(t, f, map[strObl]ProcessResult[strObl, string]{
		"A": chg("A.1", "A.2", "A.3"), "A.1": chg(), "A.2": chg("A.2.i", "A.2.ii"),
		"A.3": chg(), "A.2.i": unchanged, "A.2.ii": unchanged,
	})
	eqObls(t, ok, "A.1", "A.3")
	eqErrs(t, err)
	ok, err = process(t, f, map[strObl]ProcessResult[strObl, string]{"A.2.i": unchanged, "A.2.ii": chg()})
	eqObls(t, ok, "A.2.ii")
	eqErrs(t, err)
	ok, err = process(t, f, map[strObl]ProcessResult[strObl, string]{"A.2.i": chg("A.2.i.a"), "A.2.i.a": unchanged})
	eqObls(t, ok)
	eqErrs(t, err)
	ok, err = process(t, f, map[strObl]ProcessResult[strObl, string]{"A.2.i.a": chg()})
	eqObls(t, ok, "A", "A.2", "A.2.i", "A.2.i.a")
	eqErrs(t, err)
	ok, err = process(t, f, map[strObl]ProcessResult[strObl, string]{})
	eqObls(t, ok)
	eqErrs(t, err)
}

func TestForestToErrorsNoThrow(t *testing.T) {
	f := newTestForest()
	f.RegisterObligation("A")
	ok, err := process(t, f, map[strObl]ProcessResult[strObl, string]{
		"A": chg("A.1", "A.2", "A.3"), "A.1": unchanged, "A.2": unchanged, "A.3": unchanged,
	})
	eqObls(t, ok)
	eqErrs(t, err)
	errs := ToErrors(f, "")
	eqErrs(t, errs, ferr("", "A.1", "A"), ferr("", "A.2", "A"), ferr("", "A.3", "A"))
}

func TestForestDiamond(t *testing.T) {
	f := newTestForest()
	f.RegisterObligation("A")
	ok, err := process(t, f, map[strObl]ProcessResult[strObl, string]{
		"A": chg("A.1", "A.2"), "A.1": unchanged, "A.2": unchanged,
	})
	eqObls(t, ok)
	eqErrs(t, err)
	ok, err = process(t, f, map[strObl]ProcessResult[strObl, string]{
		"A.1": chg("D"), "A.2": chg("D"), "D": unchanged,
	})
	eqObls(t, ok)
	eqErrs(t, err)
	dCount := 0
	out := ProcessObligations(f, closureProcessor{func(o *strObl) ProcessResult[strObl, string] {
		if *o != "D" {
			t.Fatalf("unexpected %q", *o)
		}
		dCount++
		return chg()
	}})
	if dCount != 1 {
		t.Fatalf("D processed %d times", dCount)
	}
	c := slices.Clone(out.Completed)
	slices.Sort(c)
	eqObls(t, c, "A", "A.1", "A.2", "D")
	eqErrs(t, out.Errors)
	eqErrs(t, ToErrors(f, ""))

	f.RegisterObligation("A'")
	ok, err = process(t, f, map[strObl]ProcessResult[strObl, string]{
		"A'": chg("A'.1", "A'.2"), "A'.1": unchanged, "A'.2": unchanged,
	})
	eqObls(t, ok)
	eqErrs(t, err)
	ok, err = process(t, f, map[strObl]ProcessResult[strObl, string]{
		"A'.1": chg("D'", "A'"), "A'.2": chg("D'"), "D'": unchanged, "A'": unchanged,
	})
	eqObls(t, ok)
	eqErrs(t, err)
	dCount = 0
	out = ProcessObligations(f, closureProcessor{func(o *strObl) ProcessResult[strObl, string] {
		if *o != "D'" {
			t.Fatalf("unexpected %q", *o)
		}
		dCount++
		return perr("operation failed")
	}})
	if dCount != 1 {
		t.Fatalf("D' processed %d times", dCount)
	}
	eqObls(t, out.Completed)
	eqErrs(t, out.Errors, ferr("operation failed", "D'", "A'.1", "A'"))
	eqErrs(t, ToErrors(f, ""))
}

func TestForestDoneDependency(t *testing.T) {
	f := newTestForest()
	f.RegisterObligation("A: Sized")
	f.RegisterObligation("B: Sized")
	f.RegisterObligation("C: Sized")
	ok, err := process(t, f, map[strObl]ProcessResult[strObl, string]{
		"A: Sized": chg(), "B: Sized": chg(), "C: Sized": chg(),
	})
	eqObls(t, ok, "A: Sized", "B: Sized", "C: Sized")
	eqErrs(t, err)
	f.RegisterObligation("(A,B,C): Sized")
	ok, err = process(t, f, map[strObl]ProcessResult[strObl, string]{
		"(A,B,C): Sized": chg("A: Sized", "B: Sized", "C: Sized"),
	})
	eqObls(t, ok, "(A,B,C): Sized")
	eqErrs(t, err)
}

func TestForestOrphan(t *testing.T) {
	f := newTestForest()
	for _, o := range []strObl{"A", "B", "C1", "C2"} {
		f.RegisterObligation(o)
	}
	ok, err := process(t, f, map[strObl]ProcessResult[strObl, string]{
		"A": chg("D", "E"), "B": unchanged, "C1": chg(), "C2": chg(), "D": unchanged, "E": unchanged,
	})
	eqObls(t, ok, "C1", "C2")
	eqErrs(t, err)
	ok, err = process(t, f, map[strObl]ProcessResult[strObl, string]{
		"D": unchanged, "E": unchanged, "B": chg("D"),
	})
	eqObls(t, ok)
	eqErrs(t, err)
	ok, err = process(t, f, map[strObl]ProcessResult[strObl, string]{
		"D": unchanged, "E": perr("E is for error"),
	})
	eqObls(t, ok)
	eqErrs(t, err, ferr("E is for error", "E", "A"))
	ok, err = process(t, f, map[strObl]ProcessResult[strObl, string]{"D": perr("D is dead")})
	eqObls(t, ok)
	eqErrs(t, err, ferr("D is dead", "D"))
	eqErrs(t, ToErrors(f, ""))
}

func TestForestSimultaneousRegisterAndError(t *testing.T) {
	for _, order := range [][]strObl{{"A", "B"}, {"B", "A"}} {
		f := newTestForest()
		for _, o := range order {
			f.RegisterObligation(o)
		}
		ok, err := process(t, f, map[strObl]ProcessResult[strObl, string]{
			"A": perr("An error"), "B": chg("A"),
		})
		eqObls(t, ok)
		eqErrs(t, err, ferr("An error", "A"))
	}
}
