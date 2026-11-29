package backend

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cmd/compile/internal/ssa"
)

// TestStressParallel compiles many small functions concurrently from all
// cores, links them and runs one.
func TestStressParallel(t *testing.T) {
	n := 20000
	if testing.Short() {
		n = 2000
	}
	ssa.PhaseOption("check", "off", 1, "")
	defer ssa.PhaseOption("check", "on", 1, "")

	m := NewModule(Options{})
	sig := NewSignature(RustCall, []Param{Scalar(I64), Scalar(I64)}, []Type{I64}, false)
	syms := make([]*Symbol, n)
	for i := range syms {
		syms[i] = m.DeclareFunc(fmt.Sprintf("f%d", i), sig, Global, Hidden)
	}
	start := time.Now()
	var next atomic.Int64
	var wg sync.WaitGroup
	errs := make(chan error, runtime.GOMAXPROCS(0))
	for range runtime.GOMAXPROCS(0) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1) - 1)
				if i >= n {
					return
				}
				if err := buildStressFunc(m, syms, i); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	compileTime := time.Since(start)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	printf := m.DeclareFunc("printf", sigPrintf, Global, Default)
	fmtD := cstring(t, m, "fmt_d", "%lld\n")
	mainSym := m.DeclareFunc("main", sigMain, Global, Default)
	fb := m.NewFunction(mainSym)
	k := n - 1
	printI64(t, fb, printf, fmtD, fb.Call(syms[k], fb.Iconst(I64, 1000), fb.Iconst(I64, 3))[0])
	printI64(t, fb, printf, fmtD, fb.Call(syms[stressStubs-1], fb.Iconst(I64, 77), fb.Iconst(I64, 4))[0])
	fb.Return(fb.Iconst(I32, 0))
	finish(t, fb)
	t0 := time.Now()
	p := newProgram(t)
	p.addModule(m)
	writeTime := time.Since(t0)
	t.Logf("compiled %d functions in %v on %d threads: %.0f functions/s; object written in %v",
		n, compileTime, runtime.GOMAXPROCS(0), float64(n)/compileTime.Seconds(), writeTime)
	t1 := time.Now()
	out, code := p.run()
	t.Logf("link+run %v", time.Since(t1))
	if want := fmt.Sprintf("%d\n%d\n", stressRef(k, 1000, 3), stressRef(stressStubs-1, 77, 4)); out != want || code != 0 {
		t.Fatalf("got %q (exit %d), want %q", out, code, want)
	}
}

// stressStubs functions of the stress test call their own asm stub.
const stressStubs = 1000

// buildStressFunc defines f<i>(x, y): a loop with a branch and a call to
// the previous function.
func buildStressFunc(m *Module, syms []*Symbol, i int) error {
	fb := m.NewFunction(syms[i])
	x, y := fb.Params()[0], fb.Params()[1]
	acc := fb.DeclareVar(I64)
	j := fb.DeclareVar(I64)
	fb.Def(acc, fb.Bxor(x, fb.Iconst(I64, int64(i))))
	fb.Def(j, fb.Iconst(I64, 0))
	head, body, odd, even, join, done := fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock()
	fb.Jump(head)
	fb.SwitchToBlock(head)
	fb.Brif(fb.Icmp(IntSLt, fb.Use(j), y), body, done)
	fb.SwitchToBlock(body)
	fb.Brif(fb.Band(fb.Use(j), fb.Iconst(I64, 1)), odd, even)
	fb.SwitchToBlock(odd)
	fb.Def(acc, fb.Iadd(fb.Imul(fb.Use(acc), fb.Iconst(I64, 3)), fb.Iconst(I64, int64(i%97))))
	fb.Jump(join)
	fb.SwitchToBlock(even)
	fb.Def(acc, fb.Bxor(fb.Use(acc), fb.Ushr(fb.Use(acc), fb.Iconst(I8, 7))))
	fb.Jump(join)
	fb.SwitchToBlock(join)
	fb.Def(j, fb.Iadd(fb.Use(j), fb.Iconst(I64, 1)))
	fb.Jump(head)
	fb.SwitchToBlock(done)
	r := fb.Use(acc)
	if i < stressStubs {
		// An inline-asm stub per function, appended concurrently.
		st := stub(m, fmt.Sprintf("stress_stub%d", i), fmt.Sprintf("\tlea rax, [rdi + %d]", i))
		r = fb.Iadd(r, fb.CallRegs(st, []RegIn{{RDI, x}}, []RegOut{{RAX, I64}})[0])
	}
	if i > 0 && i%10 != 0 {
		r = fb.Iadd(r, fb.Call(syms[i-1], x, fb.Iconst(I64, 1))[0])
	}
	fb.Return(r)
	return fb.Finish()
}

func stressRef(i int, x, y int64) int64 {
	acc := x ^ int64(i)
	for j := int64(0); j < y; j++ {
		if j&1 != 0 {
			acc = acc*3 + int64(i%97)
		} else {
			acc ^= int64(uint64(acc) >> 7)
		}
	}
	if i < stressStubs {
		acc += x + int64(i)
	}
	if i > 0 && i%10 != 0 {
		acc += stressRef(i-1, x, 1)
	}
	return acc
}
