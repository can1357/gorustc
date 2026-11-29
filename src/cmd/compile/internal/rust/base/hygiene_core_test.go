//go:build hygiene_core

// The core roundtrip test expands core through the whole frontend (driver,
// resolve, ...), so base's own tests would fail whenever any of those
// packages is mid-edit; it runs with -tags hygiene_core.

package base_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/resolve"
)

type tcxEnv struct{ tcx *middle.Ctxt }

func (e tcxEnv) DefPathHash(d base.DefId) uint64            { return e.tcx.DefPathHash(d) }
func (tcxEnv) SpanAnchor(base.Pos) (uint64, base.Pos, bool) { return 0, 0, false }

// TestHygieneRoundtripCore encodes every expansion and syntax context
// created while expanding core, re-imports them under a fresh crate number
// (new expansion ids, new file positions) and checks that marks,
// normalization, editions, `$crate`/`crate` roots, expansion data, call-site
// locations and glob adjustment agree.
func TestHygieneRoundtripCore(t *testing.T) {
	if testing.Short() {
		t.Skip("expands core")
	}
	tc := os.Getenv("GORUSTC_TOOLCHAIN")
	if tc == "" {
		home, _ := os.UserHomeDir()
		tc = filepath.Join(home, ".rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu")
	}
	if _, err := os.Stat(filepath.Join(tc, "lib/rustlib/src/rust/library/core/src/lib.rs")); err != nil {
		t.Skip("no sysroot sources")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "lib.rs"), []byte("#![no_std]\npub fn f() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sess, err := driver.NewSession([]string{"--edition=2021", "--crate-type", "lib", "-C", "panic=abort", "lib.rs"}, os.Environ(), dir)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	tcx := middle.New(sess)
	if _, err := resolve.RunEager(tcx); err != nil {
		t.Fatalf("eager phase: %v", err)
	}
	var core base.CrateNum = ^base.CrateNum(0)
	for _, c := range sess.Graph.Crates {
		if c.Name == "core" {
			core = c.Num
		}
	}
	sm := sess.Sources

	nexpn, nctxt := base.HygieneCountsForTest()
	isCore := map[base.ExpnId]bool{}
	var expns []base.ExpnId
	for i := uint32(1); i < nexpn; i++ {
		x := base.ExpnId(i)
		if !base.ExpnHasDataForTest(x) {
			continue
		}
		if o, ok := base.DeriveOwnerForTest(sm, x); ok && o == core {
			isCore[x] = true
			expns = append(expns, x)
		}
	}
	var ctxts []base.SyntaxCtxt
	for i := uint32(1); i < nctxt; i++ {
		c := base.SyntaxCtxt(i)
		all := true
		for _, m := range c.Marks() {
			all = all && isCore[m.Expn]
		}
		if all {
			ctxts = append(ctxts, c)
		}
	}
	if len(expns) < 1000 || len(ctxts) < 1000 {
		t.Fatalf("only %d expansions, %d contexts of core", len(expns), len(ctxts))
	}

	t0 := time.Now()
	enc := base.NewSpanEncoder(sm, core, func(base.CrateNum) (uint32, bool) { return 0, false })
	var w codec.Writer
	for _, x := range expns {
		enc.Expn(&w, x)
	}
	for _, c := range ctxts {
		enc.Ctxt(&w, c)
	}
	hyg, src := enc.Finish(func(w *codec.Writer, d base.DefId) { w.Uvarint(uint64(d.Krate)); w.Uvarint(uint64(d.Index)) },
		base.NewStableHasher(sm, tcxEnv{tcx}))
	t1 := time.Now()

	fresh := base.CrateNum(len(sess.Graph.Crates) + 100)
	dec := base.NewSpanDecoder(fresh, sm, hyg, src,
		func(r *codec.Reader) base.DefId {
			return base.DefId{Krate: base.CrateNum(r.Uvarint()), Index: base.DefIndex(r.Uvarint())}
		},
		func(uint32) *base.SpanDecoder { t.Fatal("core has no deps"); return nil })
	r := codec.NewReader(w.Bytes())
	m := map[base.ExpnId]base.ExpnId{base.RootExpn: base.RootExpn}
	for _, x := range expns {
		m[x] = dec.Expn(r)
	}
	ic := make([]base.SyntaxCtxt, len(ctxts))
	for i := range ctxts {
		ic[i] = dec.Ctxt(r)
	}
	t2 := time.Now()
	t.Logf("core: %d expansions, %d contexts, %d files; HYGIENE %d bytes, SOURCES %d bytes; encode %v, import all %v",
		len(expns), len(ctxts), len(enc.FilesForTest()), len(hyg), len(src), t1.Sub(t0), t2.Sub(t1))

	mapped := func(c base.SyntaxCtxt) []base.Mark {
		ms := c.Marks()
		for i := range ms {
			ms[i].Expn = m[ms[i].Expn]
		}
		return ms
	}
	for i, c := range ctxts {
		d := ic[i]
		if !slices.Equal(mapped(c), d.Marks()) {
			t.Fatalf("ctxt %v: marks %v, imported %v", c, mapped(c), d.Marks())
		}
		if !slices.Equal(mapped(c.NormalizeToMacros20()), d.NormalizeToMacros20().Marks()) ||
			!slices.Equal(mapped(c.NormalizeToMacroRules()), d.NormalizeToMacroRules().Marks()) {
			t.Fatalf("ctxt %v: normalization differs", c)
		}
		if c.Edition(base.Edition2015) != d.Edition(base.Edition2015) {
			t.Fatalf("ctxt %v: edition differs", c)
		}
		for _, name := range []string{"$crate", "crate"} {
			x, ok := base.CrateRootMark(base.Ident{Name: name, Span: base.Span{Ctxt: c}})
			y, ok2 := base.CrateRootMark(base.Ident{Name: name, Span: base.Span{Ctxt: d}})
			if ok != ok2 || m[x] != y {
				t.Fatalf("ctxt %v: CrateRootMark(%s) differs", c, name)
			}
		}
		g, gi := ctxts[(i*7+3)%len(ctxts)], ic[(i*7+3)%len(ctxts)]
		x := ctxts[(i*13+5)%len(ctxts)].OuterExpn()
		c1, d1 := c, d
		s1, h1, ok1 := c1.GlobAdjust(x, base.Span{Ctxt: g})
		s2, h2, ok2 := d1.GlobAdjust(m[x], base.Span{Ctxt: gi})
		if ok1 != ok2 || h1 != h2 || m[s1] != s2 || !slices.Equal(mapped(c1), d1.Marks()) {
			t.Fatalf("GlobAdjust(%v, %v, %v) differs after import", c, x, g)
		}
		c1, d1 = c, d
		s1, h1, ok1 = c1.ReverseGlobAdjust(x, base.Span{Ctxt: g})
		s2, h2, ok2 = d1.ReverseGlobAdjust(m[x], base.Span{Ctxt: gi})
		if ok1 != ok2 || h1 != h2 || m[s1] != s2 || !slices.Equal(mapped(c1), d1.Marks()) {
			t.Fatalf("ReverseGlobAdjust(%v, %v, %v) differs after import", c, x, g)
		}
	}
	for _, x := range expns {
		a, b := x.ExpnData(), m[x].ExpnData()
		if a.Kind != b.Kind || a.Edition != b.Edition || a.MacroDefId != b.MacroDefId ||
			a.ParentModule != b.ParentModule || a.LocalInnerMacros != b.LocalInnerMacros || m[a.Parent] != b.Parent {
			t.Fatalf("expansion %v: data %+v, imported %+v", x, *a, *b)
		}
		for _, p := range [][2]base.Span{{a.CallSite, b.CallSite}, {a.DefSite, b.DefSite}} {
			if sm.Loc(p[0]) != sm.Loc(p[1]) || !slices.Equal(mapped(p[0].Ctxt), p[1].Ctxt.Marks()) {
				t.Fatalf("expansion %v: span %s imported as %s", x, sm.Loc(p[0]), sm.Loc(p[1]))
			}
			if !p[0].IsDummy() {
				f, g := sm.File(p[0].Lo), sm.File(p[1].Lo)
				l1, c1 := f.CharLineCol(p[0].Lo)
				l2, c2 := g.CharLineCol(p[1].Lo)
				if !g.IsImported() || l1 != l2 || c1 != c2 || sm.Text(p[0]) != sm.Text(p[1]) || p[0].Edition(sm) != p[1].Edition(sm) {
					t.Fatalf("expansion %v: span %s %d:%d imported as %d:%d", x, sm.Loc(p[0]), l1, c1, l2, c2)
				}
			}
		}
		if c, ok := x.ExpansionCause(); ok {
			c2, ok2 := m[x].ExpansionCause()
			if !ok2 || sm.Loc(c) != sm.Loc(c2) {
				t.Fatalf("expansion %v: cause %s, imported %s", x, sm.Loc(c), sm.Loc(c2))
			}
		}
	}
}
