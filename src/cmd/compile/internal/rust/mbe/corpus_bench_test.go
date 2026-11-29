package mbe

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// stdCorpus is the invocation corpus of TestMetadataRoundtrip: every macro
// definition of core, alloc and std, and up to 40 invocations per macro
// found in the same sources, in file order.
type stdCorpus struct {
	env    *Env
	invocs []corpusInvoc
	tokens int // argument tokens of all invocations
}

type corpusInvoc struct {
	m        *Macro
	krate    base.CrateNum
	callSite base.Span
	args     syntax.TokenStream
}

var (
	stdCorpusOnce sync.Once
	stdCorpusVal  *stdCorpus
)

func loadStdCorpus(tb testing.TB) *stdCorpus {
	lib := filepath.Join(os.Getenv("HOME"), ".rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu/lib/rustlib/src/rust/library")
	if _, err := os.Stat(lib); err != nil {
		tb.Skipf("standard library sources not found: %v", err)
	}
	stdCorpusOnce.Do(func() {
		rt := newRoundtrip(&testing.T{})
		for i, name := range []string{"core", "alloc", "std"} {
			rt.loadCrate(base.CrateNum(i+1), filepath.Join(lib, name, "src"))
		}
		for _, f := range rt.files {
			for _, d := range f.defs {
				m := rt.defs[d.krate]
				if m == nil {
					m = make(map[string][]rtDef)
					rt.defs[d.krate] = m
				}
				m[d.def.Name] = append(m[d.def.Name], d)
			}
		}
		c := &stdCorpus{env: rt.envA}
		compiled := make(map[*Def]*Macro)
		count := make(map[*Def]int)
		for _, f := range rt.files {
			for _, inv := range f.invocs {
				segs := inv.Path.Segments
				for _, d := range rt.candidates(f.krate, segs[len(segs)-1].Ident.Name) {
					if count[d.def] >= 40 {
						continue
					}
					m, ok := compiled[d.def]
					if !ok {
						m, _ = Compile(d.def)
						compiled[d.def] = m
					}
					if m == nil {
						continue
					}
					callSite := inv.Path.Span.To(inv.Args.DSpan.Entire())
					// Keep only invocations that expand: failures are
					// rare in real code (cfg variants of one name here).
					expn := corpusExpn(m, callSite)
					c.env.Crate = f.krate
					if _, _, err := m.Expand(c.env, expn, callSite, inv.Args.Tokens); err != nil {
						continue
					}
					count[d.def]++
					c.invocs = append(c.invocs, corpusInvoc{m: m, krate: f.krate, callSite: callSite, args: inv.Args.Tokens})
					c.tokens += countTokens(inv.Args.Tokens)
				}
			}
		}
		stdCorpusVal = c
	})
	return stdCorpusVal
}

func corpusExpn(m *Macro, callSite base.Span) base.ExpnId {
	return base.NewExpn(base.ExpnData{Kind: base.MacroExpnKind(base.MacroBang, m.Name()), CallSite: callSite,
		Edition: m.Edition(), MacroDefId: base.NoDef, ParentModule: base.NoDef})
}

// BenchmarkStdCorpus expands every invocation of the corpus once per
// iteration, each with a fresh expansion (registering the expansions is
// not timed). Metrics are per invocation.
func BenchmarkStdCorpus(b *testing.B) {
	c := loadStdCorpus(b)
	if len(c.invocs) == 0 {
		b.Fatal("empty corpus")
	}
	expns := make([]base.ExpnId, len(c.invocs))
	b.ReportAllocs()
	iters := 0
	for b.Loop() {
		iters++
		b.StopTimer()
		for j := range c.invocs {
			expns[j] = corpusExpn(c.invocs[j].m, c.invocs[j].callSite)
		}
		b.StartTimer()
		for j := range c.invocs {
			inv := &c.invocs[j]
			c.env.Crate = inv.krate
			if _, _, err := inv.m.Expand(c.env, expns[j], inv.callSite, inv.args); err != nil {
				b.Fatal(err)
			}
		}
	}
	n := float64(iters * len(c.invocs))
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/n/1000, "µs/invoc")
	b.ReportMetric(float64(len(c.invocs)), "invocs")
	b.ReportMetric(float64(c.tokens)/float64(len(c.invocs)), "argtoks/invoc")
}
