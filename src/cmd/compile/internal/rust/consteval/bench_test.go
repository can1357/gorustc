package consteval

import (
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// Each iteration of the benchmarked loops executes 3 statements and 2
// terminators (5 interpreter steps).
const stepsPerIter = 5

// loopConst builds `const: u64 = { let mut i = 0; let mut s = 0;
// while i < n { s += i; i += 1 } s }`.
func (e *testEnv) loopConst(n uint64) base.DefId {
	u64 := ty.Types.U64
	k, f := e.newConst(u64)
	i, s, c := f.tmp(u64), f.tmp(u64), f.tmp(ty.Types.Bool)
	f.block(gotoB(1), asg(pl(i), use(cint(0, u64))), asg(pl(s), use(cint(0, u64))))
	f.block(switchInt(cp(pl(c)), []uint64{0}, []mir.BasicBlock{3}, 2), asg(pl(c), bin(mir.BinLt, cp(pl(i)), cbits(base.U128From64(n), u64))))
	f.block(gotoB(1), asg(pl(s), bin(mir.BinAdd, cp(pl(s)), cp(pl(i)))), asg(pl(i), bin(mir.BinAdd, cp(pl(i)), cint(1, u64))))
	f.block(ret(), asg(pl(0), use(cp(pl(s)))))
	f.done()
	return k
}

// fillConst builds a 4 KiB `[u8; 4096]` filled by a loop `a[i] = i as u8`.
func (e *testEnv) fillConst() base.DefId {
	u8, us := ty.Types.U8, ty.Types.Usize
	arr := ty.NewArrayUsize(u8, 4096)
	k, f := e.newConst(arr)
	a, i, c := f.tmp(arr), f.tmp(us), f.tmp(ty.Types.Bool)
	f.block(gotoB(1), asg(pl(a), &mir.Repeat{Operand: cint(0, u8), Count: ty.NewUsizeConst(4096)}), asg(pl(i), use(cint(0, us))))
	f.block(switchInt(cp(pl(c)), []uint64{0}, []mir.BasicBlock{3}, 2), asg(pl(c), bin(mir.BinLt, cp(pl(i)), cint(4096, us))))
	f.block(gotoB(1), asg(idx(pl(a), i), cast(mir.CastIntToInt, cp(pl(i)), u8)), asg(pl(i), bin(mir.BinAdd, cp(pl(i)), cint(1, us))))
	f.block(ret(), asg(pl(0), use(cp(pl(a)))))
	f.done()
	return k
}

// runUncached evaluates def without the query cache.
func runUncached(b *testing.B, e *testEnv, def base.DefId) {
	b.Helper()
	r := evalToAllocationRaw(e.tcx, gid(def))
	if r.Err != nil {
		b.Fatal(r.Err)
	}
}

func BenchmarkConstLoop1e6(b *testing.B) {
	e := newTestEnv(&testing.T{})
	k := e.loopConst(1_000_000)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		runUncached(b, e, k)
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/(1e6*stepsPerIter), "ns/step")
}

func BenchmarkArrayFill4K(b *testing.B) {
	e := newTestEnv(&testing.T{})
	k := e.fillConst()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		runUncached(b, e, k)
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/(4096*stepsPerIter), "ns/step")
}

// TestLoopAllocations checks that the interpreter's steady state does not
// allocate per step.
func TestLoopAllocations(t *testing.T) {
	e := newTestEnv(t)
	small, big := e.loopConst(10), e.loopConst(10010)
	measure := func(k base.DefId) float64 {
		return testing.AllocsPerRun(5, func() {
			if r := evalToAllocationRaw(e.tcx, gid(k)); r.Err != nil {
				t.Fatal(r.Err)
			}
		})
	}
	a, b := measure(small), measure(big)
	perStep := (b - a) / (10000 * stepsPerIter)
	if perStep > 0.001 {
		t.Fatalf("%.4f allocations per step (%v vs %v)", perStep, a, b)
	}
	fill := e.fillConst()
	if got := intOf(t, mir.ScalarValue(mir.ScalarFromUint(base.U128From64(uint64(e.tcx.GlobalAlloc(middle.EvalToAllocationRawQuery.Get(e.tcx, gid(fill)).Alloc.AllocId).Memory.Bytes[300])), 1))); got.Lo != 300%256 {
		t.Fatalf("a[300] = %d", got.Lo)
	}
}
