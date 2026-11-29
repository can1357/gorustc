package codegen

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// stressFuncs is the number of generated functions of TestStressParallel.
const stressFuncs = 20000

// stressK returns the multiplier of function i.
func stressK(i int) uint64 { return uint64(i)*2654435761 | 1 }

// stressStep is f_i's own computation on x (the reference model).
func stressStep(i int, x uint64) uint64 {
	y := x*stressK(i) + uint64(i)
	if (y>>3)&1 == 0 {
		return y ^ (y >> 7)
	}
	return y + 0x9e3779b97f4a7c15
}

// TestStressParallel compiles 20,000 small functions on all cores: f_i(x)
// does arithmetic, branches on a bit and calls f_{i-1}, xoring its index
// into the result. main prints f_{N-1}(seed), checked against a Go model,
// and the code generation throughput is logged.
func TestStressParallel(t *testing.T) {
	if testing.Short() {
		t.Skip("stress test in -short mode")
	}
	w := aggWorld(t)
	printf := w.printfDecl()
	u64 := ty.Types.U64
	defs := make([]base.DefId, stressFuncs)
	for i := range defs {
		defs[i] = w.fnDecl(fmt.Sprintf("stress_f%d", i), ty.AbiRust, u64, u64)
	}
	for i, d := range defs {
		b := w.body(u64, u64)
		bb0, bt, bf, bj := b.bb(), b.bb(), b.bb(), b.bb()
		a := b.aggTmp(bb0, u64, binop(mir.BinMul, cp(b.arg(0)), mir.ConstFromScalar(u64, mir.ScalarFromU64(stressK(i)), base.Span{})))
		y := b.aggTmp(bb0, u64, binop(mir.BinAdd, cp(a), ci(u64, int64(i))))
		s := b.aggTmp(bb0, u64, binop(mir.BinShr, cp(y), ci(u64, 3)))
		bit := b.aggTmp(bb0, u64, binop(mir.BinBitAnd, cp(s), ci(u64, 1)))
		b.aggSwitch(bb0, cp(bit), u128s(0), []mir.BasicBlock{bt}, bf)
		sh := b.aggTmp(bt, u64, binop(mir.BinShr, cp(y), ci(u64, 7)))
		b.assign(bt, pl(y), binop(mir.BinBitXor, cp(y), cp(sh)))
		b.gotoBB(bt, bj)
		b.assign(bf, pl(y), binop(mir.BinAdd, cp(y), mir.ConstFromScalar(u64, mir.ScalarFromU64(0x9e3779b97f4a7c15), base.Span{})))
		b.gotoBB(bf, bj)
		if i == 0 {
			b.assign(bj, pl(0), use_(cp(y)))
			b.ret(bj)
		} else {
			r := b.tmp(u64)
			bb := b.bb()
			b.call(bj, w.fnOp(defs[i-1]), pl(r), bb, cp(y))
			b.assign(bb, pl(0), binop(mir.BinBitXor, cp(r), ci(u64, int64(i))))
			b.ret(bb)
		}
		w.define(d, b.finish(d))
	}
	const seed = 12345
	main := w.cMain()
	{
		b := w.body(ty.Types.I32)
		bb, bb1 := b.bb(), b.bb()
		r := b.tmp(u64)
		b.call(bb, w.fnOp(defs[stressFuncs-1]), pl(r), bb1, ci(u64, seed))
		pr := b.printer(printf, bb1)
		pr.printf("%lu\n", cp(r))
		b.aggRetI32(pr.cur, 0)
		w.define(main, b.finish(main))
	}

	// Reference: f_i(x) = f_{i-1}(step_i(x)) ^ i, f_0(x) = step_0(x).
	xs := make([]uint64, stressFuncs)
	x := uint64(seed)
	for i := stressFuncs - 1; i >= 0; i-- {
		x = stressStep(i, x)
		xs[i] = x
	}
	want := xs[0]
	for i := 1; i < stressFuncs; i++ {
		want ^= uint64(i)
	}

	exe, res := w.build(Options{Jobs: 0})
	t.Logf("compiled %d functions in %v: %.0f functions/second", res.Functions, res.Duration, float64(res.Functions)/res.Duration.Seconds())
	if res.Functions < stressFuncs {
		t.Errorf("compiled %d functions, want at least %d", res.Functions, stressFuncs)
	}
	out, err := exec.Command(exe).Output()
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != fmt.Sprint(want) {
		t.Fatalf("checksum %s, want %d", got, want)
	}
}
