package middle

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

var (
	benchCrateQ  = NewQuery[base.CrateNum, *int]("bench_crate")
	benchStructQ = NewQuery[LayoutKey, *int]("bench_struct")
	benchHashedQ = NewHashedQuery[LayoutKey, *int]("bench_hashed", func(k LayoutKey) uint64 {
		return ty.HashTy(k.Env.Hash(), k.Ty)
	})
	benchSFQ = NewQuery[base.DefId, *int]("bench_single_flight")
)

func init() { benchSFQ.SingleFlight() }

func benchLayoutKey() LayoutKey {
	pe := ty.NewParamEnv(ty.TraitRef{Def: base.DefId{Krate: 0, Index: 5}, Args: ty.NewArgs(ty.TypeArg(ty.NewParam(0, "T")))}.ToPredicate())
	return LayoutKey{Env: ty.TypingEnv{Mode: ty.PostAnalysis, ParamEnv: pe}, Ty: ty.NewRef(ty.NewTup(ty.Types.U8, ty.Types.I64), ty.Immut)}
}

func benchHit[K comparable](b *testing.B, q *Query[K, *int], k K, parallel bool) {
	tcx := newTestCtxt("a")
	q.ProvideFor(tcx, func(tcx *Ctxt, _ K) *int { v := 1; return &v })
	q.Get(tcx, k)
	b.ReportAllocs()
	if !parallel {
		for range b.N {
			q.Get(tcx, k)
		}
		return
	}
	b.RunParallel(func(pb *testing.PB) {
		h := tcx.Fork()
		for pb.Next() {
			q.Get(h, k)
		}
	})
}

func BenchmarkHitDefId(b *testing.B) {
	benchHit(b, testSquare, base.DefId{Krate: 0, Index: 77}, false)
}
func BenchmarkHitDefIdParallel(b *testing.B) {
	benchHit(b, testSquare, base.DefId{Krate: 0, Index: 77}, true)
}
func BenchmarkHitSingleFlightDefId(b *testing.B) {
	benchHit(b, benchSFQ, base.DefId{Krate: 0, Index: 77}, false)
}
func BenchmarkHitCrateNum(b *testing.B)         { benchHit(b, benchCrateQ, base.CrateNum(0), false) }
func BenchmarkHitCrateNumParallel(b *testing.B) { benchHit(b, benchCrateQ, base.CrateNum(0), true) }
func BenchmarkHitStruct(b *testing.B)           { benchHit(b, benchStructQ, benchLayoutKey(), false) }
func BenchmarkHitStructParallel(b *testing.B)   { benchHit(b, benchStructQ, benchLayoutKey(), true) }
func BenchmarkHitHashed(b *testing.B)           { benchHit(b, benchHashedQ, benchLayoutKey(), false) }
func BenchmarkHitHashedParallel(b *testing.B)   { benchHit(b, benchHashedQ, benchLayoutKey(), true) }

func BenchmarkFork(b *testing.B) {
	tcx := newTestCtxt("a")
	b.ReportAllocs()
	for range b.N {
		_ = tcx.Fork()
	}
}

func BenchmarkNew(b *testing.B) {
	b.ReportAllocs()
	for range b.N {
		newTestCtxt("a", "b")
	}
}
