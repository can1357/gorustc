package backend

import (
	"fmt"
	"strings"
	"testing"
)

const memC = `
#include <stdio.h>
#include <string.h>
#include <stdint.h>
void fill(unsigned char *p, long n) { for (long i = 0; i < n; i++) p[i] = (unsigned char)(i * 7 + 3); }
void ref_memmove(unsigned char *p, long d, long s, long n) { memmove(p + d, p + s, n); }
void ref_memcpy(unsigned char *dst, const unsigned char *src, long n) { memcpy(dst, src, n); }
void ref_memset(unsigned char *p, int c, long n) { memset(p, c, n); }
void cmp(const char *what, long arg, const unsigned char *a, const unsigned char *b, long n) {
	for (long i = 0; i < n; i++) if (a[i] != b[i]) { printf("%s %ld: mismatch at %ld: %d != %d\n", what, arg, i, a[i], b[i]); return; }
	printf("%s %ld ok\n", what, arg);
}
void align(const char *what, void *p, long a) { printf("%s aligned %d\n", what, ((uintptr_t)p % a) == 0); }
void show64(const unsigned char *p) { uint64_t v; memcpy(&v, p, 8); printf("%016llx\n", (unsigned long long)v); }
void show32(const unsigned char *p) { uint32_t v; memcpy(&v, p, 4); printf("%08x\n", v); }
void show16(const unsigned char *p) { uint16_t v; memcpy(&v, p, 2); printf("%04x\n", v); }
void showd(double d) { printf("%g\n", d); }
long touch(unsigned char *p, long n) { volatile long s = 0; for (long i = 0; i < n; i += 4096) s += p[i]; return p[0] + p[n-1]; }
`

func TestMemory(t *testing.T) {
	m := NewModule(Options{})
	v := func(ps ...Param) *Signature { return NewSignature(CCall, ps, nil, false) }
	P, L, I := Scalar(Ptr), Scalar(I64), Scalar(I32)
	fill := m.DeclareFunc("fill", v(P, L), Global, Default)
	refMove := m.DeclareFunc("ref_memmove", v(P, L, L, L), Global, Default)
	refCpy := m.DeclareFunc("ref_memcpy", v(P, P, L), Global, Default)
	refSet := m.DeclareFunc("ref_memset", v(P, I, L), Global, Default)
	cmp := m.DeclareFunc("cmp", v(P, L, P, P, L), Global, Default)
	alignf := m.DeclareFunc("align", v(P, P, L), Global, Default)
	show64 := m.DeclareFunc("show64", v(P), Global, Default)
	show32 := m.DeclareFunc("show32", v(P), Global, Default)
	show16 := m.DeclareFunc("show16", v(P), Global, Default)
	showd := m.DeclareFunc("showd", v(Scalar(F64)), Global, Default)
	touch := m.DeclareFunc("touch", NewSignature(CCall, []Param{P, L}, []Type{I64}, false), Global, Default)
	printf := m.DeclareFunc("printf", sigPrintf, Global, Default)
	fmtD := cstring(t, m, "fmt_d", "%lld\n")
	strs := map[string]*Symbol{}
	str := func(s string) *Symbol {
		if strs[s] == nil {
			strs[s] = cstring(t, m, fmt.Sprintf("str%d", len(strs)), s)
		}
		return strs[s]
	}
	var want strings.Builder

	const N = 8192
	mainSym := m.DeclareFunc("main", sigMain, Global, Default)
	fb := m.NewFunction(mainSym)
	xs, ys := fb.CreateStackSlot(N, 16), fb.CreateStackSlot(N, 16)
	x, y := fb.StackAddr(xs, 0), fb.StackAddr(ys, 0)
	reset := func() {
		fb.Call(fill, x, fb.Iconst(I64, N))
		fb.Call(fill, y, fb.Iconst(I64, N))
	}
	check := func(what string, arg int64) {
		fb.Call(cmp, fb.SymbolAddr(str(what), 0), fb.Iconst(I64, arg), x, y, fb.Iconst(I64, N))
		fmt.Fprintf(&want, "%s %d ok\n", what, arg)
	}
	sizes := []int64{1, 2, 3, 4, 5, 7, 8, 9, 12, 15, 16, 17, 31, 32, 63, 64, 100, 191, 192, 255, 256, 257, 300, 1000, 1024, 1500, 4000}
	for _, n := range sizes {
		reset()
		fb.Memcpy(fb.StackAddr(xs, 4096+3), fb.StackAddr(xs, 5), n)
		fb.Call(refCpy, fb.StackAddr(ys, 4096+3), fb.StackAddr(ys, 5), fb.Iconst(I64, n))
		check("memcpy", n)
	}
	for _, n := range sizes {
		for _, d := range []int64{-3, 1, 7, 64} { // overlapping in both directions
			reset()
			fb.Memmove(fb.StackAddr(xs, 2048+d), fb.StackAddr(xs, 2048), n)
			fb.Call(refMove, y, fb.Iconst(I64, 2048+d), fb.Iconst(I64, 2048), fb.Iconst(I64, n))
			check("memmove", n*1000+d)
		}
	}
	for _, n := range sizes {
		for _, c := range []int64{0, 0xab} {
			reset()
			fb.Memset(fb.StackAddr(xs, 11), fb.Iconst(I32, c), n)
			fb.Call(refSet, fb.StackAddr(ys, 11), fb.Iconst(I32, c), fb.Iconst(I64, n))
			check("memset", n*1000+c)
		}
	}
	// Dynamic sizes (libc calls), with sizes loaded from memory.
	szSlot := fb.CreateStackSlot(8, 8)
	fb.Store(fb.Iconst(I64, 777), fb.StackAddr(szSlot, 0), 0)
	dyn := fb.Load(I64, fb.StackAddr(szSlot, 0), 0)
	reset()
	fb.MemcpyDyn(fb.StackAddr(xs, 4000), fb.StackAddr(xs, 1), dyn)
	fb.Call(refCpy, fb.StackAddr(ys, 4000), fb.StackAddr(ys, 1), fb.Iconst(I64, 777))
	check("memcpydyn", 777)
	reset()
	fb.MemmoveDyn(fb.StackAddr(xs, 10), fb.StackAddr(xs, 1), dyn)
	fb.Call(refMove, y, fb.Iconst(I64, 10), fb.Iconst(I64, 1), fb.Iconst(I64, 777))
	check("memmovedyn", 777)
	reset()
	fb.MemsetDyn(fb.StackAddr(xs, 3), fb.Load(I8, fb.StackAddr(szSlot, 0), 0), dyn)
	fb.Call(refSet, fb.StackAddr(ys, 3), fb.Iconst(I32, 777&0xff), fb.Iconst(I64, 777))
	check("memsetdyn", 777)

	// Unaligned stores and loads.
	reset()
	fb.Store(fb.Iconst(I64, 0x1122334455667788), x, 1)
	fb.Call(show64, fb.StackAddr(xs, 1))
	fb.Store(fb.Iconst(I32, 0x99aabbcc), x, 13)
	fb.Call(show32, fb.StackAddr(xs, 13))
	fb.Store(fb.Iconst(I16, 0x1357), x, 21)
	fb.Call(show16, fb.StackAddr(xs, 21))
	fb.Store(fb.Fconst64(2.75), x, 33)
	fb.Call(showd, fb.Load(F64, x, 33))
	fb.Store(fb.Fconst32(-1.5), x, 43)
	fb.Call(showd, fb.Fpromote(fb.Load(F32, x, 43)))
	want.WriteString("1122334455667788\n99aabbcc\n1357\n2.75\n-1.5\n")
	// Load an unaligned i64 out of the fill pattern: bytes 3..10.
	fb.Call(fill, x, fb.Iconst(I64, 64))
	l := fb.Load(I64, x, 3)
	printI64(t, fb, printf, fmtD, l)
	var w uint64
	for i := 7; i >= 0; i-- {
		w = w<<8 | uint64(byte((3+i)*7+3))
	}
	fmt.Fprintf(&want, "%d\n", int64(w))
	l16 := fb.Load(I16, x, 7)
	printI64(t, fb, printf, fmtD, fb.Uextend(I64, l16))
	fmt.Fprintf(&want, "%d\n", int(byte(8*7+3))<<8|int(byte(7*7+3)))

	// Stack slot alignment, including over-aligned slots.
	for i, a := range []int64{1, 16, 4, 16, 64, 1, 32, 16, 128} {
		s := fb.CreateStackSlot(int64(5+i*3), a)
		fb.Call(alignf, fb.SymbolAddr(str(fmt.Sprintf("slot%d", i)), 0), fb.StackAddr(s, 0), fb.Iconst(I64, a))
		fmt.Fprintf(&want, "slot%d aligned 1\n", i)
	}
	fb.Return(fb.Iconst(I32, 0))
	finish(t, fb)

	// A function with a multi-megabyte frame.
	sigBig := NewSignature(RustCall, nil, []Type{I64}, false)
	big := m.DeclareFunc("bigframe", sigBig, Local, Default)
	{
		fb := m.NewFunction(big)
		const size = 3 << 20
		s := fb.CreateStackSlot(size, 16)
		small := fb.CreateStackSlot(24, 16)
		fb.Store(fb.Iconst(I8, 5), fb.StackAddr(s, 0), 0)
		fb.Store(fb.Iconst(I8, 9), fb.StackAddr(s, size-1), 0)
		fb.Store(fb.Iconst(I64, 1000), fb.StackAddr(small, 0), 0)
		fb.Call(alignf, fb.SymbolAddr(str("big"), 0), fb.StackAddr(s, 0), fb.Iconst(I64, 16))
		r := fb.Call(touch, fb.StackAddr(s, 0), fb.Iconst(I64, size))[0]
		fb.Return(fb.Iadd(r, fb.Load(I64, fb.StackAddr(small, 0), 0)))
		finish(t, fb)
	}
	// Patch main: call bigframe (main was finished, so use a second caller).
	sigVoid := NewSignature(CCall, nil, nil, false)
	ctor := m.DeclareFunc("run_big", sigVoid, Local, Default)
	{
		fb := m.NewFunction(ctor)
		printI64(t, fb, printf, fmtD, fb.Call(big)[0])
		fb.Return()
		finish(t, fb)
	}
	initArr := m.DeclareData("init_run_big", Local, Default)
	if err := m.DefineData(initArr, DataDef{Size: 8, Align: 8, Section: ".init_array", Relocs: []DataReloc{{Offset: 0, Target: ctor}}}); err != nil {
		t.Fatal(err)
	}
	p := newProgram(t)
	p.addModule(m)
	p.addC(memC)
	// .init_array runs before main.
	p.expect("big aligned 1\n1014\n"+want.String(), 0)
}

// TestRegisterPressure keeps more values alive than there are registers.
func TestRegisterPressure(t *testing.T) {
	const n = 48
	m := NewModule(Options{})
	data := make([]byte, 8*n)
	vals := make([]int64, n)
	for i := range vals {
		vals[i] = int64(i*i*31 + 7)
		for k := range 8 {
			data[8*i+k] = byte(uint64(vals[i]) >> (8 * k))
		}
	}
	tab := m.DeclareData("tab", Local, Default)
	m.DefineData(tab, DataDef{Bytes: data, Align: 8, Writable: true})
	printf := m.DeclareFunc("printf", sigPrintf, Global, Default)
	fmtD := cstring(t, m, "fmt_d", "%lld\n")
	sig := NewSignature(RustCall, []Param{Scalar(Ptr)}, []Type{I64, F64}, false)
	f := m.DeclareFunc("pressure", sig, Local, Default)
	{
		fb := m.NewFunction(f)
		p := fb.Params()[0]
		var xs []Value
		var fs []Value
		for i := range n {
			xs = append(xs, fb.Load(I64, p, int64(8*i)))
			fs = append(fs, fb.FcvtFromSint(F64, fb.Load(I64, p, int64(8*i))))
		}
		// A call in the middle forces everything into stack slots.
		fb.Call(printf, fb.SymbolAddr(fmtD, 0), xs[0])
		acc := fb.Iconst(I64, 0)
		facc := fb.Fconst64(0)
		for i := range n {
			acc = fb.Iadd(acc, fb.Imul(xs[i], xs[n-1-i]))
			facc = fb.Fadd(facc, fb.Fmul(fs[i], fb.Fconst64(float64(i+1))))
		}
		fb.Return(acc, facc)
		finish(t, fb)
	}
	mainSym := m.DeclareFunc("main", sigMain, Global, Default)
	fb := m.NewFunction(mainSym)
	r := fb.Call(f, fb.SymbolAddr(tab, 0))
	printI64(t, fb, printf, fmtD, r[0])
	printI64(t, fb, printf, fmtD, fb.FcvtToSintSat(I64, r[1]))
	fb.Return(fb.Iconst(I32, 0))
	finish(t, fb)
	var acc int64
	var facc float64
	for i := range n {
		acc += vals[i] * vals[n-1-i]
		facc += float64(vals[i]) * float64(i+1)
	}
	p := newProgram(t)
	p.addModule(m)
	p.expect(fmt.Sprintf("%d\n%d\n%d\n", vals[0], acc, int64(facc)), 0)
}

// TestBacktrace walks generated frames with glibc's backtrace (libgcc
// unwinder over .eh_frame), including a frame with a large stack frame
// and functions without frames.
func TestBacktrace(t *testing.T) {
	m := NewModule(Options{})
	sigV := NewSignature(CCall, nil, nil, false)
	bt := m.DeclareFunc("bt", sigV, Global, Default)
	sigR := NewSignature(RustCall, []Param{Scalar(I64)}, []Type{I64}, false)
	f3 := m.DeclareFunc("gen_f3", sigR, Global, Default)
	f2 := m.DeclareFunc("gen_f2", sigR, Global, Default)
	f1 := m.DeclareFunc("gen_f1", NewSignature(CCall, []Param{Scalar(I64)}, []Type{I64}, false), Global, Default)
	{
		fb := m.NewFunction(f3)
		fb.Call(bt)
		fb.Return(fb.Iadd(fb.Params()[0], fb.Iconst(I64, 1)))
		finish(t, fb)
	}
	{
		fb := m.NewFunction(f2)
		s := fb.CreateStackSlot(100000, 16)
		fb.Store(fb.Params()[0], fb.StackAddr(s, 0), 0)
		r := fb.Call(f3, fb.Load(I64, fb.StackAddr(s, 0), 0))[0]
		fb.Return(fb.Iadd(r, fb.Load(I64, fb.StackAddr(s, 0), 0)))
		finish(t, fb)
	}
	{
		fb := m.NewFunction(f1)
		fb.Return(fb.Call(f2, fb.Params()[0])[0])
		finish(t, fb)
	}
	p := newProgram(t)
	p.addModule(m)
	p.addC(`
#include <execinfo.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>
void bt(void) {
	void *pcs[32];
	int n = backtrace(pcs, 32);
	char **names = backtrace_symbols(pcs, n);
	for (int i = 0; i < n; i++) {
		const char *s = strchr(names[i], '(');
		if (s && (strncmp(s + 1, "gen_", 4) == 0 || strncmp(s + 1, "main", 4) == 0)) {
			int len = strcspn(s + 1, "+)");
			printf("%.*s\n", len, s + 1);
		}
	}
}
long gen_f1(long);
int main(void) { printf("%ld\n", gen_f1(20)); return 0; }
`)
	p.ldflags = append(p.ldflags, "-rdynamic")
	p.expect("gen_f3\ngen_f2\ngen_f1\nmain\n41\n", 0)
}
