package backend

import (
	"fmt"
	"strings"
	"testing"
)

// TestTailCall checks that direct and indirect tail calls do not grow the
// stack (10 million levels deep), including with stack-passed arguments
// that the tail call permutes.
func TestTailCall(t *testing.T) {
	m := NewModule(Options{})
	printf := m.DeclareFunc("printf", sigPrintf, Global, Default)
	fmtD := cstring(t, m, "fmt_d", "%lld\n")

	// count(n, acc) = n == 0 ? acc : become count(n-1, acc+n)
	sig2 := NewSignature(RustCall, []Param{Scalar(I64), Scalar(I64)}, []Type{I64}, false)
	count := m.DeclareFunc("count", sig2, Local, Default)
	{
		fb := m.NewFunction(count)
		n, acc := fb.Params()[0], fb.Params()[1]
		done, rec := fb.CreateBlock(), fb.CreateBlock()
		fb.Brif(fb.Icmp(IntEq, n, fb.Iconst(I64, 0)), done, rec)
		fb.SwitchToBlock(done)
		fb.Return(acc)
		fb.SwitchToBlock(rec)
		fb.TailCall(count, fb.Isub(n, fb.Iconst(I64, 1)), fb.Iadd(acc, n))
		finish(t, fb)
	}

	// even/odd through function pointers stored in a table:
	// even(n) = n == 0 ? 1 : become table[1](n-1); odd(n) = n == 0 ? 0 : become table[0](n-1)
	sig1 := NewSignature(RustCall, []Param{Scalar(I64)}, []Type{I64}, false)
	even := m.DeclareFunc("even", sig1, Local, Default)
	odd := m.DeclareFunc("odd", sig1, Local, Default)
	table := m.DeclareData("table", Local, Default)
	m.DefineData(table, DataDef{Size: 16, Align: 8, Relocs: []DataReloc{{0, even, 0}, {8, odd, 0}}})
	for i, s := range []*Symbol{even, odd} {
		fb := m.NewFunction(s)
		n := fb.Params()[0]
		done, rec := fb.CreateBlock(), fb.CreateBlock()
		fb.Brif(fb.Icmp(IntEq, n, fb.Iconst(I64, 0)), done, rec)
		fb.SwitchToBlock(done)
		fb.Return(fb.Iconst(I64, int64(1-i)))
		fb.SwitchToBlock(rec)
		other := fb.Load(Ptr, fb.SymbolAddr(table, 0), int64(8*(1-i)))
		fb.TailCallIndirect(sig1, other, fb.Isub(n, fb.Iconst(I64, 1)))
		finish(t, fb)
	}

	// rot(n, a0..a11): 13 integer arguments, so several on the stack.
	// n == 0 ? a0 + 2*a1 + ... + 12*a11 : become rot(n-1, a1, ..., a11, a0)
	const na = 12
	params := []Param{Scalar(I64)}
	for range na {
		params = append(params, Scalar(I64))
	}
	sigRot := NewSignature(RustCall, params, []Type{I64}, false)
	rot := m.DeclareFunc("rot", sigRot, Local, Default)
	{
		fb := m.NewFunction(rot)
		p := fb.Params()
		done, rec := fb.CreateBlock(), fb.CreateBlock()
		fb.Brif(fb.Icmp(IntEq, p[0], fb.Iconst(I64, 0)), done, rec)
		fb.SwitchToBlock(done)
		sum := fb.Iconst(I64, 0)
		for i := range na {
			sum = fb.Iadd(sum, fb.Imul(p[1+i], fb.Iconst(I64, int64(i+1))))
		}
		fb.Return(sum)
		fb.SwitchToBlock(rec)
		args := []Value{fb.Isub(p[0], fb.Iconst(I64, 1))}
		args = append(args, p[2:]...)
		args = append(args, p[1])
		fb.TailCall(rot, args...)
		finish(t, fb)
	}

	// aligned() returns its own address modulo 4096.
	sig0 := NewSignature(RustCall, nil, []Type{I64}, false)
	aligned := m.DeclareFunc("aligned", sig0, Local, Default)
	aligned.SetAlign(4096)
	{
		fb := m.NewFunction(aligned)
		fb.Return(fb.Band(fb.PtrToInt(fb.SymbolAddr(aligned, 0)), fb.Iconst(I64, 4095)))
		finish(t, fb)
	}

	mainSym := m.DeclareFunc("main", sigMain, Global, Default)
	fb := m.NewFunction(mainSym)
	printI64(t, fb, printf, fmtD, fb.Call(count, fb.Iconst(I64, 10_000_000), fb.Iconst(I64, 0))[0])
	printI64(t, fb, printf, fmtD, fb.Call(even, fb.Iconst(I64, 10_000_001))[0])
	printI64(t, fb, printf, fmtD, fb.Call(odd, fb.Iconst(I64, 10_000_001))[0])
	for _, n := range []int64{0, 5, 1_000_003} {
		args := []Value{fb.Iconst(I64, n)}
		for i := range na {
			args = append(args, fb.Iconst(I64, int64(1)<<(4*i)))
		}
		printI64(t, fb, printf, fmtD, fb.Call(rot, args...)[0])
	}
	printI64(t, fb, printf, fmtD, fb.Call(aligned)[0])
	fb.Return(fb.Iconst(I32, 0))
	finish(t, fb)

	var want strings.Builder
	fmt.Fprintf(&want, "%d\n0\n1\n", int64(10_000_000)*(10_000_000+1)/2)
	for _, n := range []int{0, 5, 1_000_003} {
		var sum int64
		for i := range na {
			// After n rotations, slot i holds original argument (i+n)%na.
			sum += int64(i+1) * int64(1) << (4 * ((i + n) % na))
		}
		fmt.Fprintf(&want, "%d\n", sum)
	}
	want.WriteString("0\n")
	p := newProgram(t)
	p.addModule(m)
	p.expect(want.String(), 0)
}
