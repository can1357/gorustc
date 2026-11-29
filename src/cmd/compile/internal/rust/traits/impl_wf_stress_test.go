package traits_test

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/pipeline"
	"cmd/compile/internal/rust/resolve"
	"cmd/compile/internal/rust/traits"
	"cmd/compile/internal/rust/ty"
)

// TestImplWfStress checks, for every trait impl of the crates loaded by a
// std hello world, what rustc's wfcheck/compare_impl_item verified for the
// sysroot: in the impl's param env and crate view, (1) the impl's own where-clauses, (2)
// the trait's predicates (super-predicates and where-clauses) instantiated
// with the impl's trait ref, (3) the item bounds of every associated
// type, with the impl's type for the projection, (4) the impl's trait ref
// itself and (5) the well-formedness of the impl header's types are
// provable. Any error
// or ambiguity is a solver bug (or a bug of a query it consumes). It is a
// bring-up tool:
//
//	GORUSTC_TRAITS_WF_STRESS=std go test -run TestImplWfStress -v cmd/compile/internal/rust/traits
//
// The variable names one crate of the session or `*` for all of them.
// GORUSTC_TRAITS_WF_STRESS_FILTER restricts impls to def paths matching a
// regexp; GORUSTC_TRAITS_WF_STRESS_OUT writes every failure to a file.
func TestImplWfStress(t *testing.T) {
	crate := os.Getenv("GORUSTC_TRAITS_WF_STRESS")
	if crate == "" {
		t.Skip("set GORUSTC_TRAITS_WF_STRESS=<crate> to run")
	}
	var filter *regexp.Regexp
	if f := os.Getenv("GORUSTC_TRAITS_WF_STRESS_FILTER"); f != "" {
		filter = regexp.MustCompile(f)
	}
	pipeline.Install()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.rs")
	if err := os.WriteFile(src, []byte("fn main() { println!(\"hello\"); }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{"--edition", "2024", "--crate-type", "bin", "--crate-name", "hello", "-C", "panic=abort", src}
	sess, err := driver.NewSession(args, os.Environ(), dir)
	if err != nil {
		t.Fatal(err)
	}
	tcx := middle.New(sess)
	if _, err := resolve.RunEager(tcx); err != nil {
		t.Fatal(err)
	}
	var impls []base.DefId
	for _, c := range sess.Graph.Crates {
		if crate != "*" && c.Name != crate {
			continue
		}
		for _, d := range tcx.HirCrateItems(c.Num).FreeItems {
			if tcx.DefKind(d) == base.DefImpl && tcx.DefData(d).ImplOfTrait {
				impls = append(impls, d)
			}
		}
	}
	if len(impls) == 0 {
		t.Fatalf("no trait impls in crate %s", crate)
	}

	type failure struct{ impl, kind, msg string }
	var (
		mu       sync.Mutex
		failures []failure
		goals    int
		checked  int
		next     int
		wg       sync.WaitGroup
	)
	for range runtime.GOMAXPROCS(0) {
		wg.Add(1)
		go func(tcx *middle.Ctxt) {
			defer wg.Done()
			for {
				mu.Lock()
				i := next
				next++
				mu.Unlock()
				if i >= len(impls) {
					return
				}
				impl := impls[i]
				name := func() (s string) {
					defer func() {
						if recover() != nil {
							s = fmt.Sprint(impl)
						}
					}()
					return tcx.DefPathStr(impl)
				}()
				if filter != nil && !filter.MatchString(name) {
					continue
				}
				n, fs := checkImplWf(tcx, impl)
				mu.Lock()
				goals += n
				checked++
				for _, f := range fs {
					failures = append(failures, failure{name, f[0], f[1]})
				}
				mu.Unlock()
			}
		}(tcx.Fork())
	}
	wg.Wait()

	digits := regexp.MustCompile(`[0-9]+`)
	buckets := map[string][]failure{}
	for _, f := range failures {
		key := f.kind + ": " + digits.ReplaceAllString(f.msg, "N")
		if len(key) > 200 {
			key = key[:200]
		}
		buckets[key] = append(buckets[key], f)
	}
	keys := make([]string, 0, len(buckets))
	for k := range buckets {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return len(buckets[keys[i]]) > len(buckets[keys[j]]) })
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s: %d trait impls, %d goals, %d failures, %d buckets\n", crate, checked, goals, len(failures), len(keys))
	for _, k := range keys {
		fs := buckets[k]
		fmt.Fprintf(&sb, "[%d] %s\n    e.g. %s: %s\n", len(fs), k, fs[0].impl, fs[0].msg)
	}
	t.Log(sb.String())
	if out := os.Getenv("GORUSTC_TRAITS_WF_STRESS_OUT"); out != "" {
		var all strings.Builder
		for _, f := range failures {
			fmt.Fprintf(&all, "%s\t%s\t%s\n", f.impl, f.kind, f.msg)
		}
		os.WriteFile(out, []byte(sb.String()+"\n"+all.String()), 0o644)
	}
}

// checkImplWf proves the obligations of one impl; it returns the number of
// goals and the failures as (kind, message) pairs.
func checkImplWf(tcx *middle.Ctxt, impl base.DefId) (goals int, fails [][2]string) {
	fail := func(kind, msg string) { fails = append(fails, [2]string{kind, msg}) }
	defer func() {
		if r := recover(); r != nil {
			msg := fmt.Sprint(r)
			kind := "panic"
			if ice, ok := r.(*base.ICE); ok {
				msg = ice.Msg
				if ice.Unsupported {
					kind = "unsupported"
				}
			}
			fail(kind, msg)
		}
	}()
	if tcx.ImplPolarity(impl) != ty.ImplPositive {
		return 0, nil
	}
	tr := tcx.ImplTraitHeader(impl).TraitRef
	prove := func(kind string, env ty.ParamEnv, preds []*ty.Predicate) {
		// In the impl's crate view, as rustc's wfcheck of that crate.
		infcx := traits.NewInferCtxt(tcx, ty.NonBodyAnalysisEnv(impl, env))
		ocx := traits.NewObligationCtxt(infcx)
		cause := infer.DummyCause()
		for _, p := range preds {
			goals++
			p = traits.OcxNormalize(ocx, cause, env, p)
			ocx.RegisterObligation(infer.NewObligation(cause, env, p))
		}
		for _, e := range ocx.EvaluateObligationsErrorOnAmbiguity() {
			code := "error"
			if !e.IsTrueError() {
				code = "ambiguity"
			}
			fail(kind+" "+code, ty.PrintPredicate(tcx, infer.ResolveVarsIfPossible(infcx, e.Obligation.Predicate)))
		}
	}
	env := tcx.ParamEnv(impl)

	// (1) The impl's own where-clauses.
	var own []*ty.Predicate
	for _, sp := range tcx.PredicatesOf(impl).Predicates {
		own = append(own, sp.Pred)
	}
	prove("impl where-clause", env, own)

	// (2) The trait's predicates for the impl's trait ref.
	var trs []*ty.Predicate
	for _, sp := range tcx.PredicatesOf(tr.Def).Instantiate(tcx, tr.Args) {
		trs = append(trs, sp.Pred)
	}
	prove("trait predicate", env, trs)

	// (4) The impl's own trait ref (selection must find this impl or an
	// equivalent where-clause; specializing impls make it ambiguous only
	// with inference variables, which there are none of).
	prove("impl trait ref", env, []*ty.Predicate{tr.ToPredicate()})

	// (5) Well-formedness of the impl header's types (rustc
	// check_impl's WF of the trait ref).
	var wf []*ty.Predicate
	for _, a := range tr.Args.Slice() {
		if a.IsType() {
			wf = append(wf, ty.NewWellFormed(ty.TypeTerm(a.Ty())))
		}
	}
	prove("impl header WF", env, wf)

	// (3) Item bounds of the associated types (rustc check_type_bounds).
	for _, d := range tcx.AssociatedItemDefIds(impl) {
		item := tcx.AssociatedItem(d)
		if item.Kind != ty.AssocType || item.Rpitit != ty.NotRpitit || !item.TraitItem.IsValid() || !tcx.Defaultness(d).IsFinal() {
			continue
		}
		implGen := tcx.GenericsOf(d)
		own := ty.IdentityArgs(tcx, d).Slice()[implGen.ParentCount:]
		args := ty.NewArgs(append(append([]ty.GenericArg(nil), tr.Args.Slice()...), own...)...)
		var bounds []*ty.Predicate
		for _, c := range tcx.ItemBounds(item.TraitItem).Slice() {
			bounds = append(bounds, ty.Instantiate(c, args))
		}
		prove("assoc type bound", tcx.ParamEnv(d), bounds)
	}
	return goals, fails
}
