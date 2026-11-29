//go:build collect_stress

package collect_test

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
	"cmd/compile/internal/rust/collect"
	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/pipeline"
	"cmd/compile/internal/rust/resolve"
	"cmd/compile/internal/rust/ty"
)

// TestCollectStdStress runs the item collection queries on every
// definition of the crates of a std hello-world session (core, alloc,
// std, ...) from all CPUs and prints a histogram of the failures. It is a
// bring-up tool, run on demand:
//
//	GORUSTC_COLLECT_STRESS=1 go test -tags collect_stress -run TestCollectStdStress -v cmd/compile/internal/rust/collect
//
// (The build tag keeps the whole pipeline out of the package's normal test
// build.)
//
// GORUSTC_COLLECT_STRESS=core,alloc restricts the crates;
// GORUSTC_COLLECT_STRESS_OUT=file writes every failure.
func TestCollectStdStress(t *testing.T) {
	env := os.Getenv("GORUSTC_COLLECT_STRESS")
	if env == "" {
		t.Skip("set GORUSTC_COLLECT_STRESS=1 (or a crate list) to run")
	}
	pipeline.Install()
	dir := t.TempDir()
	src := filepath.Join(dir, "hello.rs")
	if err := os.WriteFile(src, []byte("fn main() { println!(\"hello\"); }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sess, err := driver.NewSession([]string{"--edition", "2024", "--crate-type", "bin", "--crate-name", "hello", src}, os.Environ(), dir)
	if err != nil {
		t.Fatal(err)
	}
	tcx := middle.New(sess)
	if _, err := resolve.RunEager(tcx); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{}
	if env != "1" {
		for _, c := range strings.Split(env, ",") {
			want[c] = true
		}
	}
	var defs []base.DefId
	forced := map[base.CrateNum]int{}
	for _, c := range sess.Graph.Crates {
		if len(want) > 0 && !want[c.Name] {
			continue
		}
		collect.ForceCrateDefs(tcx, c.Num)
		forced[c.Num] = tcx.NumDefs(c.Num)
		for i := range tcx.NumDefs(c.Num) {
			defs = append(defs, base.DefId{Krate: c.Num, Index: base.DefIndex(i)})
		}
	}

	type failure struct{ def, query, msg string }
	var (
		mu       sync.Mutex
		failures []failure
		next     int
		calls    int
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
				if i >= len(defs) {
					return
				}
				d := defs[i]
				n := 0
				for _, q := range stressQueries(tcx, d) {
					n++
					func() {
						defer func() {
							if r := recover(); r != nil {
								msg := fmt.Sprint(r)
								if ice, ok := r.(*base.ICE); ok {
									msg = ice.Msg
									if ice.Unsupported {
										msg = "unsupported: " + msg
									}
								}
								mu.Lock()
								failures = append(failures, failure{safePath(tcx, d), q.name, msg})
								mu.Unlock()
							}
						}()
						q.run()
					}()
				}
				mu.Lock()
				calls += n
				mu.Unlock()
			}
		}(tcx.Fork())
	}
	wg.Wait()
	for _, c := range sess.Graph.Crates {
		n, ok := forced[c.Num]
		if !ok || tcx.NumDefs(c.Num) == n {
			continue
		}
		var grown []string
		for i := n; i < tcx.NumDefs(c.Num); i++ {
			grown = append(grown, safePath(tcx, base.DefId{Krate: c.Num, Index: base.DefIndex(i)}))
		}
		t.Errorf("crate %s: def table grew after ForceCrateDefs (%d -> %d): %v", c.Name, n, tcx.NumDefs(c.Num), grown)
	}

	digits := regexp.MustCompile(`[0-9]+`)
	paths := regexp.MustCompile("`[^`]*`|[a-z_]+(::[A-Za-z_{}#0-9<>]+)+")
	buckets := map[string][]failure{}
	for _, f := range failures {
		key := f.query + ": " + f.msg
		key = paths.ReplaceAllString(key, "P")
		key = digits.ReplaceAllString(key, "N")
		if len(key) > 160 {
			key = key[:160]
		}
		buckets[key] = append(buckets[key], f)
	}
	keys := make([]string, 0, len(buckets))
	for k := range buckets {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(buckets[keys[i]]) != len(buckets[keys[j]]) {
			return len(buckets[keys[i]]) > len(buckets[keys[j]])
		}
		return keys[i] < keys[j]
	})
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d definitions, %d query calls, %d failures, %d buckets\n", len(defs), calls, len(failures), len(keys))
	for _, k := range keys {
		fs := buckets[k]
		fmt.Fprintf(&sb, "[%d] %s\n    e.g. %s: %s\n", len(fs), k, fs[0].def, fs[0].msg)
	}
	t.Log(sb.String())
	if out := os.Getenv("GORUSTC_COLLECT_STRESS_OUT"); out != "" {
		var all strings.Builder
		for _, f := range failures {
			fmt.Fprintf(&all, "%s\t%s\t%s\n", f.def, f.query, f.msg)
		}
		os.WriteFile(out, []byte(sb.String()+"\n"+all.String()), 0o644)
	}
}

func safePath(tcx *middle.Ctxt, d base.DefId) (s string) {
	defer func() {
		if recover() != nil {
			s = fmt.Sprint(d)
		}
	}()
	return tcx.DefPathDebugStr(d)
}

type stressQuery struct {
	name string
	run  func()
}

// stressQueries lists the collection queries that are valid for d.
func stressQueries(tcx *middle.Ctxt, d base.DefId) []stressQuery {
	k := tcx.DefKind(d)
	var qs []stressQuery
	add := func(name string, f func()) { qs = append(qs, stressQuery{name, f}) }
	// Definitions without a HIR node (and the hir lookup itself).
	switch k {
	case base.DefMod, base.DefUse, base.DefExternCrate, base.DefMacro, base.DefForeignMod, base.DefGlobalAsm,
		base.DefLifetimeParam, base.DefSyntheticCoroutineBody:
		add("lookup_stability", func() { tcx.LookupStability(d) })
		return qs
	}
	hirNode := func() { tcx.HirNodeByDefId(d) }
	if !succeeds(hirNode) {
		if k == base.DefAnonConst {
			// As in rustc, a const argument lowered to a const parameter
			// path leaves its AnonConst definition without HIR or uses.
			return nil
		}
		return []stressQuery{{"hir_node", hirNode}} // re-run by the caller to record the failure
	}
	parentKind := base.DefMod
	if p, ok := tcx.OptParent(d); ok {
		parentKind = tcx.DefKind(p)
	}
	inTrait := parentKind == base.DefTrait
	switch k {
	case base.DefStruct, base.DefEnum, base.DefUnion, base.DefTrait, base.DefTraitAlias, base.DefImpl,
		base.DefFn, base.DefAssocFn, base.DefAssocTy, base.DefAssocConst, base.DefTyAlias, base.DefConst,
		base.DefStatic, base.DefOpaqueTy, base.DefAnonConst, base.DefClosure, base.DefInlineConst, base.DefForeignTy:
		add("generics_of", func() { tcx.GenericsOf(d) })
		if k != base.DefClosure && k != base.DefInlineConst {
			add("predicates_of", func() { tcx.PredicatesOf(d).InstantiateIdentity(tcx) })
		}
	}
	switch k {
	case base.DefStruct, base.DefEnum, base.DefUnion, base.DefFn, base.DefAssocFn, base.DefAssocConst, base.DefConst,
		base.DefStatic, base.DefTyAlias, base.DefField, base.DefCtor, base.DefImpl, base.DefForeignTy, base.DefConstParam,
		base.DefAnonConst:
		add("type_of", func() { tcx.TypeOf(d) })
	case base.DefAssocTy:
		if !inTrait || hasTraitTyDefault(tcx, d) {
			add("type_of", func() { tcx.TypeOf(d) })
		}
	case base.DefTyParam:
		if g := tcx.GenericsOf(tcx.Parent(d)); paramHasDefault(g, d) {
			add("type_of", func() { tcx.TypeOf(d) })
		}
	}
	switch k {
	case base.DefFn, base.DefAssocFn:
		add("fn_sig", func() { tcx.FnSig(d) })
		add("codegen_fn_attrs", func() { tcx.CodegenFnAttrs(d) })
	case base.DefCtor:
		if tcx.DefData(d).CtorKind == base.CtorFn {
			add("fn_sig", func() { tcx.FnSig(d) })
		}
	case base.DefStatic:
		add("codegen_fn_attrs", func() { tcx.CodegenFnAttrs(d) })
	case base.DefStruct, base.DefEnum, base.DefUnion:
		add("adt_def", func() { tcx.AdtDef(d) })
	case base.DefImpl:
		add("impl_trait_header", func() { tcx.ImplTraitHeader(d) })
		add("associated_items", func() { tcx.AssociatedItems(d) })
	case base.DefTrait:
		add("trait_def", func() { tcx.TraitDef(d) })
		add("associated_items", func() { tcx.AssociatedItems(d) })
		add("explicit_super_predicates_of", func() { tcx.ExplicitSuperPredicatesOf(d) })
	}
	if k == base.DefAssocTy && inTrait || k == base.DefOpaqueTy {
		add("item_bounds", func() { tcx.ItemBounds(d) })
	}
	if k == base.DefAssocTy || k == base.DefAssocFn || k == base.DefAssocConst {
		add("associated_item", func() { tcx.AssociatedItem(d) })
		add("defaultness", func() { tcx.Defaultness(d) })
	}
	add("lookup_stability", func() { tcx.LookupStability(d) })
	return qs
}

func succeeds(f func()) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	f()
	return true
}

func hasTraitTyDefault(tcx *middle.Ctxt, d base.DefId) bool {
	if ti, ok := tcx.HirNodeByDefId(d).(*hir.TraitItem); ok {
		if t, ok := ti.Kind.(*hir.TraitItemType); ok {
			return t.Default != nil
		}
	}
	return false
}

func paramHasDefault(g *ty.Generics, d base.DefId) bool {
	for _, p := range g.OwnParams {
		if p.Def == d {
			return p.HasDefault
		}
	}
	return false
}
