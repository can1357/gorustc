package collect

import (
	"os"
	"path/filepath"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
)

func forceDefsSrc(t *testing.T) string {
	dir := filepath.Join("testdata", "collect")
	prelude, err := os.ReadFile(filepath.Join(dir, "prelude.rs"))
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "opaques.rs"))
	if err != nil {
		t.Fatal(err)
	}
	return caseSource(string(prelude), string(body))
}

func defPaths(tcx *middle.Ctxt) []string {
	var out []string
	for i := range tcx.NumDefs(0) {
		out = append(out, tcx.DefPathDebugStr(base.DefId{Krate: 0, Index: base.DefIndex(i)}))
	}
	return out
}

func TestForceCrateDefsClosed(t *testing.T) {
	p := newRsProg(t, forceDefsSrc(t))
	tcx := p.tcx
	before := tcx.NumDefs(0)
	ForceCrateDefs(tcx, 0)
	n := tcx.NumDefs(0)
	if n <= before {
		t.Fatalf("ForceCrateDefs created no RPITIT defs (%d -> %d)", before, n)
	}
	for i := range n {
		d := base.DefId{Krate: 0, Index: base.DefIndex(i)}
		for _, q := range stressQueriesBasic(tcx, d) {
			func() {
				defer func() { recover() }() // only def creation matters here
				q()
			}()
		}
	}
	if got := tcx.NumDefs(0); got != n {
		t.Fatalf("def table grew after ForceCrateDefs: %d -> %d; new: %v", n, got, defPaths(tcx)[n:])
	}
}

// stressQueriesBasic returns the def-creating-prone queries applicable to d.
func stressQueriesBasic(tcx *middle.Ctxt, d base.DefId) []func() {
	switch tcx.DefData(d).Kind {
	case base.DefTrait, base.DefImpl:
		return []func(){func() { tcx.AssociatedItems(d) }, func() { tcx.GenericsOf(d) }, func() { tcx.PredicatesOf(d) }}
	case base.DefFn, base.DefAssocFn, base.DefAssocTy, base.DefStruct, base.DefTyAlias, base.DefOpaqueTy:
		return []func(){func() { tcx.TypeOf(d) }, func() { tcx.GenericsOf(d) }, func() { tcx.PredicatesOf(d) }}
	}
	return nil
}

func TestForceCrateDefsDeterministic(t *testing.T) {
	src := forceDefsSrc(t)
	var tables [2][]string
	for k := range tables {
		p := newRsProg(t, src)
		ForceCrateDefs(p.tcx, 0)
		tables[k] = defPaths(p.tcx)
	}
	if len(tables[0]) != len(tables[1]) {
		t.Fatalf("def counts differ: %d vs %d", len(tables[0]), len(tables[1]))
	}
	for i := range tables[0] {
		if tables[0][i] != tables[1][i] {
			t.Errorf("DefIndex %d: %s vs %s", i, tables[0][i], tables[1][i])
		}
	}
}
