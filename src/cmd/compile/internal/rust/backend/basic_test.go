package backend

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"cmd/compile/internal/ssa"
)

func TestMain(m *testing.M) {
	initGo()
	// Verify SSA invariants after every pass in tests.
	ssa.PhaseOption("check", "on", 1, "")
	os.Exit(m.Run())
}

func TestHelloPuts(t *testing.T) {
	m := NewModule(Options{})
	puts := m.DeclareFunc("puts", sigPuts, Global, Default)
	msg := cstring(t, m, "msg", "hello, world")
	mainSym := m.DeclareFunc("main", sigMain, Global, Default)
	fb := m.NewFunction(mainSym)
	fb.Call(puts, fb.SymbolAddr(msg, 0))
	fb.Return(fb.Iconst(I32, 7))
	finish(t, fb)
	p := newProgram(t)
	p.addModule(m)
	p.expect("hello, world\n", 7)
}

func TestPrintfVariadic(t *testing.T) {
	m := NewModule(Options{})
	printf := m.DeclareFunc("printf", sigPrintf, Global, Default)
	f1 := cstring(t, m, "f1", "%d %ld %u %s|\n")
	f2 := cstring(t, m, "f2", "%.3f %g %d %.1f\n")
	f3 := cstring(t, m, "f3", "%d %d %d %d %d %d %d %d %.1f %.1f %.1f %.1f %.1f %.1f %.1f %.1f %.1f %.1f\n")
	word := cstring(t, m, "word", "str")
	mainSym := m.DeclareFunc("main", sigMain, Global, Default)
	fb := m.NewFunction(mainSym)
	fb.Call(printf, fb.SymbolAddr(f1, 0), fb.Iconst(I32, -42), fb.Iconst(I64, 1<<40), fb.Iconst(I32, -1), fb.SymbolAddr(word, 0))
	fb.Call(printf, fb.SymbolAddr(f2, 0), fb.Fconst64(3.14159), fb.Fconst64(1e100), fb.Iconst(I32, 9), fb.Fpromote(fb.Fconst32(2.5)))
	args := []Value{fb.SymbolAddr(f3, 0)}
	for i := range 8 {
		args = append(args, fb.Iconst(I32, int64(i+1)))
	}
	for i := range 10 {
		args = append(args, fb.Fconst64(float64(i)+0.5))
	}
	fb.Call(printf, args...)
	fb.Return(fb.Iconst(I32, 0))
	finish(t, fb)
	p := newProgram(t)
	p.addModule(m)
	p.expect("-42 1099511627776 4294967295 str|\n3.142 1e+100 9 2.5\n1 2 3 4 5 6 7 8 0.5 1.5 2.5 3.5 4.5 5.5 6.5 7.5 8.5 9.5\n", 0)
}

// printI64 emits printf("%lld\n", v).
func printI64(t *testing.T, fb *FunctionBuilder, printf, fmtSym *Symbol, v Value) {
	fb.Call(printf, fb.SymbolAddr(fmtSym, 0), fb.Sextend(I64, v))
}

func TestRecursionLoopsSwitch(t *testing.T) {
	m := NewModule(Options{})
	printf := m.DeclareFunc("printf", sigPrintf, Global, Default)
	fmtD := cstring(t, m, "fmt_d", "%lld\n")
	sig1 := NewSignature(RustCall, []Param{Scalar(I64)}, []Type{I64}, false)

	// fib(n) = n < 2 ? n : fib(n-1) + fib(n-2)
	fib := m.DeclareFunc("fib", sig1, Local, Default)
	{
		fb := m.NewFunction(fib)
		n := fb.Params()[0]
		small, big := fb.CreateBlock(), fb.CreateBlock()
		fb.Brif(fb.Icmp(IntSLt, n, fb.Iconst(I64, 2)), small, big)
		fb.SwitchToBlock(small)
		fb.Return(n)
		fb.SwitchToBlock(big)
		a := fb.Call(fib, fb.Isub(n, fb.Iconst(I64, 1)))[0]
		b := fb.Call(fib, fb.Isub(n, fb.Iconst(I64, 2)))[0]
		fb.Return(fb.Iadd(a, b))
		finish(t, fb)
	}

	// sumsq(n): s = 0; for i in 0..n { if i%3 == 0 { continue }; s += i*i }; s
	sumsq := m.DeclareFunc("sumsq", sig1, Local, Default)
	{
		fb := m.NewFunction(sumsq)
		n := fb.Params()[0]
		s, i := fb.DeclareVar(I64), fb.DeclareVar(I64)
		fb.Def(s, fb.Iconst(I64, 0))
		fb.Def(i, fb.Iconst(I64, 0))
		head, body, add, next, exit := fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock()
		fb.Jump(head)
		fb.SwitchToBlock(head)
		fb.Brif(fb.Icmp(IntSLt, fb.Use(i), n), body, exit)
		fb.SwitchToBlock(body)
		r := fb.Srem(fb.Use(i), fb.Iconst(I64, 3))
		fb.Brif(fb.Icmp(IntEq, r, fb.Iconst(I64, 0)), next, add)
		fb.SwitchToBlock(add)
		fb.Def(s, fb.Iadd(fb.Use(s), fb.Imul(fb.Use(i), fb.Use(i))))
		fb.Jump(next)
		fb.SwitchToBlock(next)
		fb.Def(i, fb.Iadd(fb.Use(i), fb.Iconst(I64, 1)))
		fb.Jump(head)
		fb.SwitchToBlock(exit)
		fb.Return(fb.Use(s))
		finish(t, fb)
	}

	// collatz(n): steps until 1, nested loops with an inner while.
	collatz := m.DeclareFunc("collatz", sig1, Local, Default)
	{
		fb := m.NewFunction(collatz)
		x, steps := fb.DeclareVar(I64), fb.DeclareVar(I64)
		fb.Def(x, fb.Params()[0])
		fb.Def(steps, fb.Iconst(I64, 0))
		head, body, even, odd, join, exit := fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock()
		fb.Jump(head)
		fb.SwitchToBlock(head)
		fb.Brif(fb.Icmp(IntNe, fb.Use(x), fb.Iconst(I64, 1)), body, exit)
		fb.SwitchToBlock(body)
		fb.Brif(fb.Band(fb.Use(x), fb.Iconst(I64, 1)), odd, even)
		fb.SwitchToBlock(even)
		// inner loop: halve while even
		ih, ib := fb.CreateBlock(), fb.CreateBlock()
		fb.Jump(ih)
		fb.SwitchToBlock(ih)
		fb.Brif(fb.Band(fb.Use(x), fb.Iconst(I64, 1)), join, ib)
		fb.SwitchToBlock(ib)
		fb.Def(x, fb.Ushr(fb.Use(x), fb.Iconst(I8, 1)))
		fb.Def(steps, fb.Iadd(fb.Use(steps), fb.Iconst(I64, 1)))
		fb.Jump(ih)
		fb.SwitchToBlock(odd)
		fb.Def(x, fb.Iadd(fb.Imul(fb.Use(x), fb.Iconst(I64, 3)), fb.Iconst(I64, 1)))
		fb.Def(steps, fb.Iadd(fb.Use(steps), fb.Iconst(I64, 1)))
		fb.Jump(join)
		fb.SwitchToBlock(join)
		fb.Jump(head)
		fb.SwitchToBlock(exit)
		fb.Return(fb.Use(steps))
		finish(t, fb)
	}

	// dense(n): switch over 0..9 with a jump table; sparse(n): sparse values.
	dense := m.DeclareFunc("dense", sig1, Local, Default)
	{
		fb := m.NewFunction(dense)
		var cases []SwitchCase
		for i := range 10 {
			b := fb.CreateBlock()
			cases = append(cases, SwitchCase{Value: uint64(i), Target: b})
			fb.SwitchToBlock(b)
			if i == 7 {
				fb.Return(fb.Iconst(I64, -7))
			} else {
				fb.Return(fb.Iconst(I64, int64(i*i+100)))
			}
		}
		def := fb.CreateBlock()
		fb.SwitchToBlock(fb.EntryBlock())
		fb.Switch(fb.Params()[0], cases, def)
		fb.SwitchToBlock(def)
		fb.Return(fb.Iconst(I64, -1))
		finish(t, fb)
	}
	sparseVals := []int64{-5, 3, 17, 1000, 1001, 1002, 1003, 1004, 99999, 1 << 40}
	sparse := m.DeclareFunc("sparse", sig1, Local, Default)
	{
		fb := m.NewFunction(sparse)
		var cases []SwitchCase
		ret := fb.DeclareVar(I64)
		join := fb.CreateBlock()
		for i, v := range sparseVals {
			b := fb.CreateBlock()
			cases = append(cases, SwitchCase{Value: uint64(v), Target: b})
			fb.SwitchToBlock(b)
			fb.Def(ret, fb.Iconst(I64, int64(i+1)))
			fb.Jump(join)
		}
		def := fb.CreateBlock()
		fb.SwitchToBlock(fb.EntryBlock())
		fb.Switch(fb.Params()[0], cases, def)
		fb.SwitchToBlock(def)
		fb.Def(ret, fb.Iconst(I64, 0))
		fb.Jump(join)
		fb.SwitchToBlock(join)
		fb.Return(fb.Use(ret))
		finish(t, fb)
	}
	// switch8(n): an i8 switch over negative values.
	sig8 := NewSignature(RustCall, []Param{Scalar(I8)}, []Type{I8}, false)
	switch8 := m.DeclareFunc("switch8", sig8, Local, Default)
	{
		fb := m.NewFunction(switch8)
		var cases []SwitchCase
		for _, v := range []int64{-128, -1, 0, 1, 2, 3, 127} {
			b := fb.CreateBlock()
			cases = append(cases, SwitchCase{Value: uint64(v), Target: b})
			fb.SwitchToBlock(b)
			fb.Return(fb.Iconst(I8, v/2))
		}
		def := fb.CreateBlock()
		fb.SwitchToBlock(fb.EntryBlock())
		fb.Switch(fb.Params()[0], cases, def)
		fb.SwitchToBlock(def)
		fb.Return(fb.Iconst(I8, 99))
		finish(t, fb)
	}

	mainSym := m.DeclareFunc("main", sigMain, Global, Default)
	fb := m.NewFunction(mainSym)
	var want strings.Builder
	pr := func(v Value, w int64) {
		printI64(t, fb, printf, fmtD, v)
		fmt.Fprintf(&want, "%d\n", w)
	}
	pr(fb.Call(fib, fb.Iconst(I64, 25))[0], 75025)
	pr(fb.Call(sumsq, fb.Iconst(I64, 100))[0], func() int64 {
		var s int64
		for i := int64(0); i < 100; i++ {
			if i%3 != 0 {
				s += i * i
			}
		}
		return s
	}())
	pr(fb.Call(collatz, fb.Iconst(I64, 27))[0], 111)
	for _, n := range []int64{-3, 0, 5, 7, 9, 10, 1 << 33} {
		w := int64(-1)
		if n >= 0 && n < 10 {
			w = n*n + 100
			if n == 7 {
				w = -7
			}
		}
		pr(fb.Call(dense, fb.Iconst(I64, n))[0], w)
	}
	for _, n := range []int64{-5, 3, 4, 17, 1000, 1003, 1005, 99999, 1 << 40, 2} {
		w := int64(0)
		for i, v := range sparseVals {
			if v == n {
				w = int64(i + 1)
			}
		}
		pr(fb.Call(sparse, fb.Iconst(I64, n))[0], w)
	}
	for _, n := range []int64{-128, -2, -1, 0, 3, 4, 127} {
		w := int64(99)
		switch n {
		case -128, -1, 0, 1, 2, 3, 127:
			w = n / 2
		}
		pr(fb.Call(switch8, fb.Iconst(I8, n))[0], w)
	}
	fb.Return(fb.Iconst(I32, 0))
	finish(t, fb)
	p := newProgram(t)
	p.addModule(m)
	p.expect(want.String(), 0)
}
