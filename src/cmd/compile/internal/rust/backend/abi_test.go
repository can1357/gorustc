package backend

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// abiC is compiled by cc and called from / calling into generated code.
const abiC = `
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

struct P { long a; double b; };          // INTEGER + SSE: pair in registers
struct Q { double x; long y; };          // SSE + INTEGER
struct LL { long a, b; };                // two INTEGER eightbytes
struct Big { long a, b, c; };            // MEMORY: passed on the stack
struct FF { float a, b; double c; };     // SSE + SSE

long c_many(long a1, long a2, long a3, long a4, long a5, long a6, long a7, long a8, long a9, long a10,
            double d1, double d2, double d3, double d4, double d5, double d6, double d7, double d8, double d9, double d10) {
	return a1 + 2*a2 + 3*a3 + 4*a4 + 5*a5 + 6*a6 + 7*a7 + 8*a8 + 9*a9 + 10*a10 +
		(long)(d1 + 2*d2 + 3*d3 + 4*d4 + 5*d5 + 6*d6 + 7*d7 + 8*d8 + 9*d9 + 10*d10);
}
double c_pair(long x, struct P p, struct Q q) { return x + p.a * 10 + p.b * 100 + q.x * 1000 + q.y * 10000; }
long c_stackpair(long a, long b, long c, long d, long e, struct LL s, long f) { return a + b + c + d + e + s.a * 100 + s.b * 1000 + f * 10000; }
long c_big(long x, struct Big b, long y) { return x + b.a * 10 + b.b * 100 + b.c * 1000 + y * 10000; }
long c_i128(long a, long b, long c, long d, long e, __int128 v, long f) { return a + b + c + d + e + (long)(v >> 64) * 100 + (long)v * 1000 + f * 10000; }
double c_ff(struct FF f) { return f.a + f.b * 10 + f.c * 100; }
struct P c_retpair(long a, double b) { struct P p = { a * 2, b * 2 }; return p; }
struct Q c_retq(double x, long y) { struct Q q = { x + 1, y + 1 }; return q; }
struct LL c_retll(long a) { struct LL r = { a, -a }; return r; }
struct Big c_retbig(long a) { struct Big r = { a, a + 1, a + 2 }; return r; }

// Functions defined by the generated code, called from C.
long g_many(long a1, long a2, long a3, long a4, long a5, long a6, long a7, long a8, long a9, long a10,
            double d1, double d2, double d3, double d4, double d5, double d6, double d7, double d8, double d9, double d10);
double g_pair(long x, struct P p, struct Q q);
long g_stackpair(long a, long b, long c, long d, long e, struct LL s, long f);
long g_big(long x, struct Big b, long y);
struct P g_retpair(long a, double b);
struct Q g_retq(double x, long y);
long g_callback(long x);

// Keep values live in callee-saved registers across calls into generated code.
__attribute__((noinline)) long stress_callee_saved(long n) {
	long a = n, b = n * 3, c = n * 5, d = n * 7, e = n * 11, f = n * 13, s = 0;
	for (long i = 0; i < 100; i++) {
		s += g_callback(i);
		a += i; b ^= i; c += a; d -= b; e += c ^ d; f += e;
	}
	return s + a + b + c + d + e + f;
}
long stress_ref(long n) {
	long a = n, b = n * 3, c = n * 5, d = n * 7, e = n * 11, f = n * 13, s = 0;
	for (long i = 0; i < 100; i++) {
		s += i * 3 + 1;
		a += i; b ^= i; c += a; d -= b; e += c ^ d; f += e;
	}
	return s + a + b + c + d + e + f;
}

void call_generated(void) {
	printf("g_many %ld\n", g_many(1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 1.5, 2.5, 3.5, 4.5, 5.5, 6.5, 7.5, 8.5, 9.5, 10.5));
	struct P p = { 3, 0.25 }; struct Q q = { 0.5, 7 };
	printf("g_pair %g\n", g_pair(1, p, q));
	struct LL ll = { 6, 7 };
	printf("g_stackpair %ld\n", g_stackpair(1, 2, 3, 4, 5, ll, 8));
	struct Big big = { 2, 3, 4 };
	printf("g_big %ld\n", g_big(1, big, 5));
	struct P rp = g_retpair(21, 1.25);
	printf("g_retpair %ld %g\n", rp.a, rp.b);
	struct Q rq = g_retq(2.5, 41);
	printf("g_retq %g %ld\n", rq.x, rq.y);
	long s = stress_callee_saved(17);
	printf("callee-saved %s\n", s == stress_ref(17) ? "ok" : "BROKEN");
}
`

func TestCABI(t *testing.T) {
	m := NewModule(Options{})
	printf := m.DeclareFunc("printf", sigPrintf, Global, Default)
	str := func(name, s string) *Symbol { return cstring(t, m, name, s) }
	fmtLD := str("fmt_ld", "%s %ld\n")
	fmtG := str("fmt_g", "%s %g\n")
	pr := func(fb *FunctionBuilder, label string, v Value) {
		lbl := str("lbl_"+label, label)
		if v.Type().IsFloat() {
			fb.Call(printf, fb.SymbolAddr(fmtG, 0), fb.SymbolAddr(lbl, 0), v)
		} else {
			fb.Call(printf, fb.SymbolAddr(fmtLD, 0), fb.SymbolAddr(lbl, 0), v)
		}
	}
	L, D, P := Scalar(I64), Scalar(F64), Scalar(Ptr)
	manyParams := []Param{L, L, L, L, L, L, L, L, L, L, D, D, D, D, D, D, D, D, D, D}
	sigMany := NewSignature(CCall, manyParams, []Type{I64}, false)
	sigPair := NewSignature(CCall, []Param{L, Pair(I64, F64, 0), Pair(F64, I64, 0)}, []Type{F64}, false)
	sigStackPair := NewSignature(CCall, []Param{L, L, L, L, L, Pair(I64, I64, 0), L}, []Type{I64}, false)
	sigBig := NewSignature(CCall, []Param{L, Memory(24, 8), L}, []Type{I64}, false)
	sigI128 := NewSignature(CCall, []Param{L, L, L, L, L, Pair(I64, I64, 16), L}, []Type{I64}, false)
	sigFF := NewSignature(CCall, []Param{Pair(F64, F64, 0)}, []Type{F64}, false)
	sigRetPair := NewSignature(CCall, []Param{L, D}, []Type{I64, F64}, false)
	sigRetQ := NewSignature(CCall, []Param{D, L}, []Type{F64, I64}, false)
	sigRetLL := NewSignature(CCall, []Param{L}, []Type{I64, I64}, false)
	sigRetBig := NewSignature(CCall, []Param{P, L}, []Type{Ptr}, false)
	sigCB := NewSignature(CCall, []Param{L}, []Type{I64}, false)
	sigVoid := NewSignature(CCall, nil, nil, false)

	cMany := m.DeclareFunc("c_many", sigMany, Global, Default)
	cPair := m.DeclareFunc("c_pair", sigPair, Global, Default)
	cStackPair := m.DeclareFunc("c_stackpair", sigStackPair, Global, Default)
	cBig := m.DeclareFunc("c_big", sigBig, Global, Default)
	cI128 := m.DeclareFunc("c_i128", sigI128, Global, Default)
	cFF := m.DeclareFunc("c_ff", sigFF, Global, Default)
	cRetPair := m.DeclareFunc("c_retpair", sigRetPair, Global, Default)
	cRetQ := m.DeclareFunc("c_retq", sigRetQ, Global, Default)
	cRetLL := m.DeclareFunc("c_retll", sigRetLL, Global, Default)
	cRetBig := m.DeclareFunc("c_retbig", sigRetBig, Global, Default)
	callGenerated := m.DeclareFunc("call_generated", sigVoid, Global, Default)

	// Definitions called from C.
	define := func(name string, sig *Signature, body func(fb *FunctionBuilder, p []Value)) {
		fb := m.NewFunction(m.DeclareFunc(name, sig, Global, Default))
		body(fb, fb.Params())
		finish(t, fb)
	}
	define("g_many", sigMany, func(fb *FunctionBuilder, p []Value) {
		acc := fb.Iconst(I64, 0)
		facc := fb.Fconst64(0)
		for i := range 10 {
			acc = fb.Iadd(acc, fb.Imul(p[i], fb.Iconst(I64, int64(i+1))))
			facc = fb.Fadd(facc, fb.Fmul(p[10+i], fb.Fconst64(float64(i+1))))
		}
		fb.Return(fb.Iadd(acc, fb.FcvtToSint(I64, facc)))
	})
	define("g_pair", sigPair, func(fb *FunctionBuilder, p []Value) {
		// x + p.a*10 + p.b*100 + q.x*1000 + q.y*10000
		r := fb.FcvtFromSint(F64, fb.Iadd(p[0], fb.Iadd(fb.Imul(p[1], fb.Iconst(I64, 10)), fb.Imul(p[4], fb.Iconst(I64, 10000)))))
		r = fb.Fadd(r, fb.Fmul(p[2], fb.Fconst64(100)))
		r = fb.Fadd(r, fb.Fmul(p[3], fb.Fconst64(1000)))
		fb.Return(r)
	})
	define("g_stackpair", sigStackPair, func(fb *FunctionBuilder, p []Value) {
		s := fb.Iadd(fb.Iadd(fb.Iadd(p[0], p[1]), fb.Iadd(p[2], p[3])), p[4])
		s = fb.Iadd(s, fb.Imul(p[5], fb.Iconst(I64, 100)))
		s = fb.Iadd(s, fb.Imul(p[6], fb.Iconst(I64, 1000)))
		fb.Return(fb.Iadd(s, fb.Imul(p[7], fb.Iconst(I64, 10000))))
	})
	define("g_big", sigBig, func(fb *FunctionBuilder, p []Value) {
		b := p[1]
		s := fb.Iadd(p[0], fb.Imul(fb.Load(I64, b, 0), fb.Iconst(I64, 10)))
		s = fb.Iadd(s, fb.Imul(fb.Load(I64, b, 8), fb.Iconst(I64, 100)))
		s = fb.Iadd(s, fb.Imul(fb.Load(I64, b, 16), fb.Iconst(I64, 1000)))
		fb.Return(fb.Iadd(s, fb.Imul(p[2], fb.Iconst(I64, 10000))))
	})
	define("g_retpair", sigRetPair, func(fb *FunctionBuilder, p []Value) {
		fb.Return(fb.Imul(p[0], fb.Iconst(I64, 2)), fb.Fmul(p[1], fb.Fconst64(2)))
	})
	define("g_retq", sigRetQ, func(fb *FunctionBuilder, p []Value) {
		fb.Return(fb.Fadd(p[0], fb.Fconst64(1)), fb.Iadd(p[1], fb.Iconst(I64, 1)))
	})
	define("g_callback", sigCB, func(fb *FunctionBuilder, p []Value) {
		// Clobber every allocatable register: lots of live values plus a call.
		var vs []Value
		for i := range 20 {
			vs = append(vs, fb.Imul(p[0], fb.Iconst(I64, int64(i+3))))
		}
		fb.Call(m.DeclareFunc("c_retll", sigRetLL, Global, Default), p[0])
		acc := fb.Iconst(I64, 0)
		for i, v := range vs {
			acc = fb.Bxor(acc, fb.Iadd(v, fb.Iconst(I64, int64(i))))
		}
		keep := fb.Band(acc, fb.Iconst(I64, 0))
		fb.Return(fb.Iadd(fb.Iadd(fb.Imul(p[0], fb.Iconst(I64, 3)), fb.Iconst(I64, 1)), keep))
	})

	mainSym := m.DeclareFunc("main", sigMain, Global, Default)
	fb := m.NewFunction(mainSym)
	var want strings.Builder
	var args []Value
	for i := range 10 {
		args = append(args, fb.Iconst(I64, int64(i+1)))
	}
	for i := range 10 {
		args = append(args, fb.Fconst64(float64(i)+1.5))
	}
	pr(fb, "c_many", fb.Call(cMany, args...)[0])
	fmt.Fprintf(&want, "c_many %d\n", 385+412)
	pr(fb, "c_pair", fb.Call(cPair, fb.Iconst(I64, 1), fb.Iconst(I64, 3), fb.Fconst64(0.25), fb.Fconst64(0.5), fb.Iconst(I64, 7))[0])
	fmt.Fprintf(&want, "c_pair %g\n", 1+30+25+500+70000.0)
	pr(fb, "c_stackpair", fb.Call(cStackPair, fb.Iconst(I64, 1), fb.Iconst(I64, 2), fb.Iconst(I64, 3), fb.Iconst(I64, 4), fb.Iconst(I64, 5),
		fb.Iconst(I64, 6), fb.Iconst(I64, 7), fb.Iconst(I64, 8))[0])
	fmt.Fprintf(&want, "c_stackpair %d\n", 15+600+7000+80000)
	bigSlot := fb.CreateStackSlot(24, 8)
	fb.Store(fb.Iconst(I64, 2), fb.StackAddr(bigSlot, 0), 0)
	fb.Store(fb.Iconst(I64, 3), fb.StackAddr(bigSlot, 8), 0)
	fb.Store(fb.Iconst(I64, 4), fb.StackAddr(bigSlot, 16), 0)
	pr(fb, "c_big", fb.Call(cBig, fb.Iconst(I64, 1), fb.StackAddr(bigSlot, 0), fb.Iconst(I64, 5))[0])
	fmt.Fprintf(&want, "c_big %d\n", 1+20+300+4000+50000)
	pr(fb, "c_i128", fb.Call(cI128, fb.Iconst(I64, 1), fb.Iconst(I64, 2), fb.Iconst(I64, 3), fb.Iconst(I64, 4), fb.Iconst(I64, 5),
		fb.Iconst(I64, 6), fb.Iconst(I64, 7), fb.Iconst(I64, 8))[0])
	fmt.Fprintf(&want, "c_i128 %d\n", 15+700+6000+80000)
	// struct FF {float a, b; double c}: first eightbyte holds two floats.
	ffLo := fb.Bitcast(F64, fb.Bor(fb.Uextend(I64, fb.Bitcast(I32, fb.Fconst32(1.5))), fb.Ishl(fb.Uextend(I64, fb.Bitcast(I32, fb.Fconst32(2))), fb.Iconst(I8, 32))))
	pr(fb, "c_ff", fb.Call(cFF, ffLo, fb.Fconst64(3))[0])
	fmt.Fprintf(&want, "c_ff %g\n", 1.5+20+300.0)
	rp := fb.Call(cRetPair, fb.Iconst(I64, 21), fb.Fconst64(1.25))
	pr(fb, "retpair.a", rp[0])
	pr(fb, "retpair.b", rp[1])
	want.WriteString("retpair.a 42\nretpair.b 2.5\n")
	rq := fb.Call(cRetQ, fb.Fconst64(2.5), fb.Iconst(I64, 41))
	pr(fb, "retq.x", rq[0])
	pr(fb, "retq.y", rq[1])
	want.WriteString("retq.x 3.5\nretq.y 42\n")
	rl := fb.Call(cRetLL, fb.Iconst(I64, 9))
	pr(fb, "retll.a", rl[0])
	pr(fb, "retll.b", rl[1])
	want.WriteString("retll.a 9\nretll.b -9\n")
	sret := fb.CreateStackSlot(24, 8)
	rb := fb.Call(cRetBig, fb.StackAddr(sret, 0), fb.Iconst(I64, 10))
	pr(fb, "retbig", fb.Iadd(fb.Load(I64, rb[0], 16), fb.Imul(fb.Load(I64, fb.StackAddr(sret, 0), 0), fb.Iconst(I64, 100))))
	want.WriteString("retbig 1012\n")
	fb.Call(callGenerated)
	want.WriteString("g_many 385\n") // placeholder replaced below
	fb.Return(fb.Iconst(I32, 0))
	finish(t, fb)

	wantStr := strings.Replace(want.String(), "g_many 385\n", fmt.Sprintf("g_many %d\n", 385+412)+
		fmt.Sprintf("g_pair %g\n", 1+30+25+500+70000.0)+
		fmt.Sprintf("g_stackpair %d\n", 15+600+7000+80000)+
		fmt.Sprintf("g_big %d\n", 1+20+300+4000+50000)+
		"g_retpair 42 2.5\ng_retq 3.5 42\ncallee-saved ok\n", 1)
	p := newProgram(t)
	p.addModule(m)
	p.addC(abiC)
	p.expect(wantStr, 0)
}

// TestRustCallManyArgs passes more arguments than registers in the
// internal convention, with multiple results.
func TestRustCallManyArgs(t *testing.T) {
	m := NewModule(Options{})
	printf := m.DeclareFunc("printf", sigPrintf, Global, Default)
	fmtD := cstring(t, m, "fmt_d", "%lld\n")
	var params []Param
	for range 14 {
		params = append(params, Scalar(I64))
	}
	for range 20 {
		params = append(params, Scalar(F64))
	}
	params = append(params, Scalar(I8), Scalar(F32), Scalar(I16))
	results := []Type{I64, F64, I32, I64, I64, I64, I64, I64, I64, I64, I64, I64}
	sig := NewSignature(RustCall, params, results, false)
	f := m.DeclareFunc("many", sig, Local, Default)
	{
		fb := m.NewFunction(f)
		p := fb.Params()
		acc := fb.Iconst(I64, 0)
		for i := range 14 {
			acc = fb.Iadd(acc, fb.Imul(p[i], fb.Iconst(I64, int64(i+1))))
		}
		facc := fb.Fconst64(0)
		for i := range 20 {
			facc = fb.Fadd(facc, fb.Fmul(p[14+i], fb.Fconst64(float64(i+1))))
		}
		extra := fb.Iadd(fb.Sextend(I32, p[34]), fb.Iadd(fb.FcvtToSint(I32, p[35]), fb.Sextend(I32, p[36])))
		res := []Value{acc, facc, extra}
		for i := range 9 {
			res = append(res, fb.Iadd(p[i], fb.Iconst(I64, 1000)))
		}
		fb.Return(res...)
		finish(t, fb)
	}
	mainSym := m.DeclareFunc("main", sigMain, Global, Default)
	fb := m.NewFunction(mainSym)
	var args []Value
	for i := range 14 {
		args = append(args, fb.Iconst(I64, int64(i*3+1)))
	}
	for i := range 20 {
		args = append(args, fb.Fconst64(float64(i)+0.25))
	}
	args = append(args, fb.Iconst(I8, -5), fb.Fconst32(7.75), fb.Iconst(I16, -300))
	r := fb.Call(f, args...)
	printI64(t, fb, printf, fmtD, r[0])
	printI64(t, fb, printf, fmtD, fb.FcvtToSint(I64, fb.Fmul(r[1], fb.Fconst64(4))))
	printI64(t, fb, printf, fmtD, r[2])
	sum := r[3]
	for _, v := range r[4:] {
		sum = fb.Iadd(sum, v)
	}
	printI64(t, fb, printf, fmtD, sum)
	fb.Return(fb.Iconst(I32, 0))
	finish(t, fb)
	var acc int64
	for i := range 14 {
		acc += int64(i*3+1) * int64(i+1)
	}
	var facc float64
	for i := range 20 {
		facc += (float64(i) + 0.25) * float64(i+1)
	}
	var wsum int64
	for i := range 9 {
		wsum += int64(i*3+1) + 1000
	}
	p := newProgram(t)
	p.addModule(m)
	p.expect(fmt.Sprintf("%d\n%d\n%d\n%d\n", acc, int64(facc*4), -5+7-300, wsum), 0)
}

const qsortC = `
#include <stdio.h>
#include <stdlib.h>
`

// TestCallbacksDataSymbols covers qsort calling a generated comparator,
// indirect calls through a function table in data, writable and
// zero-initialized data, and weak and hidden symbols across objects.
func TestCallbacksDataSymbols(t *testing.T) {
	m := NewModule(Options{})
	m2 := NewModule(Options{}) // second object
	printf := m.DeclareFunc("printf", sigPrintf, Global, Default)
	fmtD := cstring(t, m, "fmt_d", "%lld\n")
	sigCmp := NewSignature(CCall, []Param{Scalar(Ptr), Scalar(Ptr)}, []Type{I32}, false)
	cmp := m.DeclareFunc("cmp_desc", sigCmp, Local, Default)
	{
		fb := m.NewFunction(cmp)
		a := fb.Load(I32, fb.Params()[0], 0)
		b := fb.Load(I32, fb.Params()[1], 0)
		r := fb.Isub(fb.Uextend(I32, fb.Icmp(IntSLt, a, b)), fb.Uextend(I32, fb.Icmp(IntSGt, a, b)))
		fb.Return(r)
		finish(t, fb)
	}
	qsort := m.DeclareFunc("qsort", NewSignature(CCall, []Param{Scalar(Ptr), Scalar(I64), Scalar(I64), Scalar(Ptr)}, nil, false), Global, Default)
	nums := []int32{5, -3, 99, 0, 42, 7, -100, 13, 8, 8}
	arr := m.DeclareData("arr", Local, Default)
	var ab []byte
	for _, n := range nums {
		ab = append(ab, byte(n), byte(n>>8), byte(n>>16), byte(n>>24))
	}
	m.DefineData(arr, DataDef{Bytes: ab, Align: 4, Writable: true})

	// Function table with relocations.
	sigOp := NewSignature(RustCall, []Param{Scalar(I64), Scalar(I64)}, []Type{I64}, false)
	var ops []*Symbol
	for i, op := range []func(fb *FunctionBuilder, a, b Value) Value{(*FunctionBuilder).Iadd, (*FunctionBuilder).Isub, (*FunctionBuilder).Imul} {
		s := m.DeclareFunc(fmt.Sprintf("op%d", i), sigOp, Local, Default)
		fb := m.NewFunction(s)
		fb.Return(op(fb, fb.Params()[0], fb.Params()[1]))
		finish(t, fb)
		ops = append(ops, s)
	}
	table := m.DeclareData("optable", Local, Default)
	m.DefineData(table, DataDef{Size: 8 * 4, Align: 8, Relocs: []DataReloc{{0, ops[0], 0}, {8, ops[1], 0}, {16, ops[2], 0}, {24, arr, 8}}})

	counter := m.DeclareData("counter", Global, Hidden)
	m.DefineData(counter, DataDef{Bytes: []byte{40, 0, 0, 0, 0, 0, 0, 0}, Align: 8, Writable: true})
	zeros := m.DeclareData("zeros", Local, Default)
	m.DefineData(zeros, DataDef{Size: 4096, Align: 64, Writable: true, ZeroInit: true})

	// Weak definition overridden by a strong one in the C file; weak one
	// that stays; weak undefined reference.
	sigI := NewSignature(CCall, nil, []Type{I64}, false)
	wk1 := m.DeclareFunc("weak_overridden", sigI, Weak, Default)
	wk2 := m.DeclareFunc("weak_kept", sigI, Weak, Default)
	for i, s := range []*Symbol{wk1, wk2} {
		fb := m.NewFunction(s)
		fb.Return(fb.Iconst(I64, int64(100+i)))
		finish(t, fb)
	}
	wkData := m.DeclareData("weak_data", Weak, Default)
	m.DefineData(wkData, DataDef{Bytes: []byte{1, 2, 3, 4, 5, 6, 7, 8}, Align: 8})
	missing := m.DeclareFunc("surely_missing_function", sigI, Weak, Default)

	// Hidden function defined in the second object.
	hid := m.DeclareFunc("hidden_helper", sigI, Global, Hidden)
	{
		h2 := m2.DeclareFunc("hidden_helper", sigI, Global, Hidden)
		cnt2 := m2.DeclareData("counter", Global, Hidden)
		fb := m2.NewFunction(h2)
		c := fb.Load(I64, fb.SymbolAddr(cnt2, 0), 0)
		fb.Store(fb.Iadd(c, fb.Iconst(I64, 1)), fb.SymbolAddr(cnt2, 0), 0)
		fb.Return(fb.Iadd(c, fb.Iconst(I64, 1000)))
		finish(t, fb)
	}

	mainSym := m.DeclareFunc("main", sigMain, Global, Default)
	fb := m.NewFunction(mainSym)
	var want strings.Builder
	pr := func(v Value, w int64) {
		printI64(t, fb, printf, fmtD, v)
		fmt.Fprintf(&want, "%d\n", w)
	}
	fb.Call(qsort, fb.SymbolAddr(arr, 0), fb.Iconst(I64, int64(len(nums))), fb.Iconst(I64, 4), fb.SymbolAddr(cmp, 0))
	sorted := append([]int32(nil), nums...)
	for i := range sorted {
		for j := i + 1; j < len(sorted); j++ {
			if sorted[j] > sorted[i] {
				sorted[i], sorted[j] = sorted[j], sorted[i]
			}
		}
	}
	for i := range nums {
		pr(fb.Load(I32, fb.SymbolAddr(arr, 0), int64(4*i)), int64(sorted[i]))
	}
	// Indirect calls through the table: loop over entries.
	iv := fb.DeclareVar(I64)
	fb.Def(iv, fb.Iconst(I64, 0))
	head, body, done := fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock()
	fb.Jump(head)
	fb.SwitchToBlock(head)
	fb.Brif(fb.Icmp(IntULt, fb.Use(iv), fb.Iconst(I64, 3)), body, done)
	fb.SwitchToBlock(body)
	fp := fb.Load(Ptr, fb.IntToPtr(fb.Iadd(fb.PtrToInt(fb.SymbolAddr(table, 0)), fb.Imul(fb.Use(iv), fb.Iconst(I64, 8)))), 0)
	printI64(t, fb, printf, fmtD, fb.CallIndirect(sigOp, fp, fb.Iconst(I64, 12), fb.Use(iv))[0])
	fb.Def(iv, fb.Iadd(fb.Use(iv), fb.Iconst(I64, 1)))
	fb.Jump(head)
	fb.SwitchToBlock(done)
	want.WriteString("12\n11\n24\n")
	// Fourth table entry points at arr+8 (third element after sorting).
	pr(fb.Load(I32, fb.Load(Ptr, fb.SymbolAddr(table, 0), 24), 0), int64(sorted[2]))
	// Indirect call of a C-convention function through a pointer.
	pr(fb.CallIndirect(sigI, fb.SymbolAddr(wk2, 0))[0], 101)
	// Data.
	cnt := fb.Load(I64, fb.SymbolAddr(counter, 0), 0)
	fb.Store(fb.Iadd(cnt, fb.Iconst(I64, 2)), fb.SymbolAddr(counter, 0), 0)
	pr(fb.Call(hid)[0], 1042)
	pr(fb.Load(I64, fb.SymbolAddr(counter, 0), 0), 43)
	pr(fb.Load(I64, fb.SymbolAddr(zeros, 0), 4088), 0)
	fb.Store(fb.Iconst(I64, 77), fb.SymbolAddr(zeros, 0), 4088)
	pr(fb.Load(I64, fb.SymbolAddr(zeros, 0), 4088), 77)
	pr(fb.Call(wk1)[0], 555)
	pr(fb.Call(wk2)[0], 101)
	pr(fb.Load(I8, fb.SymbolAddr(wkData, 0), 3), 4)
	pr(fb.PtrToInt(fb.SymbolAddr(missing, 0)), 0)
	fb.Return(fb.Iconst(I32, 0))
	finish(t, fb)

	p := newProgram(t)
	p.addModule(m)
	p.addModule(m2)
	p.addC(qsortC + "long weak_overridden(void) { return 555; }\n")
	p.expect(want.String(), 0)
}

// TestSharedLibrary links generated code into a shared library loaded by a
// C program compiled with cc.
func TestSharedLibrary(t *testing.T) {
	m := NewModule(Options{})
	sigAdd := NewSignature(CCall, []Param{Scalar(I64), Scalar(F64)}, []Type{F64}, false)
	internal := m.DeclareFunc("lib_internal", NewSignature(RustCall, []Param{Scalar(I64)}, []Type{I64}, false), Local, Default)
	{
		fb := m.NewFunction(internal)
		fb.Return(fb.Imul(fb.Params()[0], fb.Iconst(I64, 3)))
		finish(t, fb)
	}
	exported := m.DeclareData("lib_counter", Global, Default)
	m.DefineData(exported, DataDef{Bytes: []byte{5, 0, 0, 0, 0, 0, 0, 0}, Align: 8, Writable: true})
	hiddenData := m.DeclareData("lib_hidden_data", Global, Hidden)
	m.DefineData(hiddenData, DataDef{Bytes: []byte{7, 0, 0, 0, 0, 0, 0, 0}, Align: 8})
	strlen := m.DeclareFunc("strlen", NewSignature(CCall, []Param{Scalar(Ptr)}, []Type{I64}, false), Global, Default)
	environ := m.DeclareData("environ", Global, Default) // external data through the GOT
	add := m.DeclareFunc("lib_add", sigAdd, Global, Default)
	{
		fb := m.NewFunction(add)
		p := fb.Params()
		x := fb.Call(internal, p[0])[0]
		c := fb.Load(I64, fb.SymbolAddr(exported, 0), 0)
		fb.Store(fb.Iadd(c, fb.Iconst(I64, 1)), fb.SymbolAddr(exported, 0), 0)
		h := fb.Load(I64, fb.SymbolAddr(hiddenData, 0), 0)
		env := fb.Load(Ptr, fb.SymbolAddr(environ, 0), 0)
		nonNull := fb.Uextend(I64, fb.Icmp(IntNe, env, fb.Iconst(Ptr, 0)))
		s := cstring(t, m, "lib_str", "four")
		l := fb.Call(strlen, fb.SymbolAddr(s, 0))[0]
		sum := fb.Iadd(fb.Iadd(x, fb.Iadd(c, h)), fb.Iadd(nonNull, l))
		fb.Return(fb.Fadd(fb.FcvtFromSint(F64, sum), p[1]))
		finish(t, fb)
	}
	p := newProgram(t)
	p.addModule(m)
	lib := p.link("libgen.so", "-shared")
	harness := filepath.Join(p.dir, "harness.c")
	writeFile(t, harness, `
#include <stdio.h>
#include <dlfcn.h>
int main(int argc, char **argv) {
	void *h = dlopen(argv[1], RTLD_NOW);
	if (!h) { printf("dlopen: %s\n", dlerror()); return 1; }
	double (*f)(long, double) = (double (*)(long, double))dlsym(h, "lib_add");
	long *ctr = (long *)dlsym(h, "lib_counter");
	printf("%g\n", f(10, 0.5));
	printf("%g\n", f(1, 0.25));
	printf("%ld %d\n", *ctr, dlsym(h, "lib_hidden_data") == NULL);
	return 0;
}
`)
	exe := filepath.Join(p.dir, "harness")
	if out, err := exec.Command("cc", "-o", exe, harness, "-ldl").CombinedOutput(); err != nil {
		t.Fatalf("cc harness: %v\n%s", err, out)
	}
	out, err := exec.Command(exe, lib).CombinedOutput()
	if err != nil {
		t.Fatalf("harness: %v\n%s", err, out)
	}
	// f(10): 30 + 5 + 7 + 1 + 4 = 47.5; f(1): 3 + 6 + 7 + 1 + 4 = 21.25
	if got, want := string(out), "47.5\n21.25\n7 1\n"; got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

const x15C = `
#include <stdio.h>
long g_zeroer(long n);           // generated, C convention
long rust_entry(long n);         // not called directly
void clobber_x15(void) { __asm__ volatile("pcmpeqd %%xmm15, %%xmm15" ::: "xmm15"); }
int main(void) {
	__asm__ volatile("pcmpeqd %%xmm15, %%xmm15" ::: "xmm15");
	printf("%ld\n", g_zeroer(5));
	return 0;
}
`

// TestX15Invariant checks that X15 (Go's zero register, used to zero
// memory) is re-established when C code calls in and after calls to C.
func TestX15Invariant(t *testing.T) {
	m := NewModule(Options{})
	clobber := m.DeclareFunc("clobber_x15", NewSignature(CCall, nil, nil, false), Global, Default)
	sigR := NewSignature(RustCall, []Param{Scalar(I64)}, []Type{I64}, false)
	// zeroSum(n): fill a 64-byte slot with n, zero it (via X15), sum the bytes.
	zeroSum := m.DeclareFunc("zero_sum", sigR, Local, Default)
	{
		fb := m.NewFunction(zeroSum)
		s := fb.CreateStackSlot(64, 16)
		p := fb.StackAddr(s, 0)
		fb.Memset(p, fb.Params()[0], 64)
		fb.Call(clobber)                   // X15 is garbage after this C call...
		fb.Memset(p, fb.Iconst(I8, 0), 64) // ...and must be zero again here.
		acc := fb.Params()[0]
		for i := int64(0); i < 64; i += 8 {
			acc = fb.Iadd(acc, fb.Load(I64, p, i))
		}
		fb.Return(acc)
		finish(t, fb)
	}
	g := m.DeclareFunc("g_zeroer", NewSignature(CCall, []Param{Scalar(I64)}, []Type{I64}, false), Global, Default)
	{
		fb := m.NewFunction(g)
		s := fb.CreateStackSlot(48, 16)
		p := fb.StackAddr(s, 0)
		fb.Memset(p, fb.Iconst(I8, 0), 48) // ABI0 code zeroes X15 itself
		r := fb.Call(zeroSum, fb.Params()[0])[0]
		fb.Return(fb.Iadd(r, fb.Load(I64, p, 40)))
		finish(t, fb)
	}
	p := newProgram(t)
	p.addModule(m)
	p.addC(x15C)
	p.expect("5\n", 0)
}

// TestSections places functions and data in custom and per-symbol sections
// and links with --gc-sections.
func TestSections(t *testing.T) {
	m := NewModule(Options{})
	puts := m.DeclareFunc("puts", sigPuts, Global, Default)
	msg := cstring(t, m, "msg", "sections ok")
	sigV := NewSignature(RustCall, nil, nil, false)
	cold := m.DeclareFunc("cold_path", sigV, Local, Default)
	cold.SetSection(".text.unlikely.cold_path")
	{
		fb := m.NewFunction(cold)
		fb.Call(puts, fb.SymbolAddr(msg, 0))
		fb.Return()
		finish(t, fb)
	}
	unused := m.DeclareFunc("unused_fn", sigV, Local, Default)
	{
		fb := m.NewFunction(unused)
		fb.Return()
		finish(t, fb)
	}
	custom := m.DeclareData("custom_data", Global, Default)
	m.DefineData(custom, DataDef{Bytes: []byte("abc\x00"), Section: ".rodata.custom"})
	mainSym := m.DeclareFunc("main", sigMain, Global, Default)
	fb := m.NewFunction(mainSym)
	fb.Call(cold)
	fb.Call(puts, fb.SymbolAddr(custom, 0))
	fb.Return(fb.Iconst(I32, 0))
	finish(t, fb)
	p := newProgram(t)
	p.addModule(m)
	p.ldflags = append(p.ldflags, "-Wl,--gc-sections")
	p.expect("sections ok\nabc\n", 0)
	out, err := exec.Command("readelf", "-SW", p.objs[0]).CombinedOutput()
	if err != nil {
		t.Skipf("readelf: %v", err)
	}
	for _, s := range []string{".text.unlikely.cold_path", ".text.main", ".text.unused_fn", ".rodata.custom", ".rodata.msg"} {
		if !strings.Contains(string(out), s+" ") {
			t.Errorf("section %s missing:\n%s", s, out)
		}
	}
}

// TestGCSections checks that unreferenced functions and data (with their
// jump tables) can be dropped by the linker, so their references to
// undefined symbols do not break the link.
func TestGCSections(t *testing.T) {
	m := NewModule(Options{})
	puts := m.DeclareFunc("puts", sigPuts, Global, Default)
	msg := cstring(t, m, "msg", "gc ok")
	sigI := NewSignature(CCall, []Param{Scalar(I64)}, []Type{I64}, false)
	missingFn := m.DeclareFunc("THIS_FUNCTION_SHOULD_BE_UNDEFINED", sigI, Global, Default)
	missingData := m.DeclareData("THIS_SYMBOL_SHOULD_BE_UNDEFINED", Global, Default)
	// An exported (no_mangle-like) function nobody calls, with a jump table.
	dead := m.DeclareFunc("unused_export", sigI, Global, Default)
	{
		fb := m.NewFunction(dead)
		var cases []SwitchCase
		ret := fb.CreateBlock()
		for i := range 8 {
			b := fb.CreateBlock()
			cases = append(cases, SwitchCase{Value: uint64(i), Target: b})
			fb.SwitchToBlock(b)
			fb.Return(fb.Call(missingFn, fb.Iconst(I64, int64(i)))[0])
		}
		fb.SwitchToBlock(fb.EntryBlock())
		fb.Switch(fb.Params()[0], cases, ret)
		fb.SwitchToBlock(ret)
		fb.Return(fb.Load(I64, fb.SymbolAddr(missingData, 0), 0))
		finish(t, fb)
	}
	deadData := m.DeclareData("unused_table", Global, Default)
	m.DefineData(deadData, DataDef{Size: 16, Align: 8, Relocs: []DataReloc{{0, missingData, 0}, {8, dead, 0}}})
	mainSym := m.DeclareFunc("main", sigMain, Global, Default)
	fb := m.NewFunction(mainSym)
	fb.Call(puts, fb.SymbolAddr(msg, 0))
	fb.Return(fb.Iconst(I32, 0))
	finish(t, fb)
	p := newProgram(t)
	p.addModule(m)
	p.ldflags = append(p.ldflags, "-Wl,--gc-sections")
	p.expect("gc ok\n", 0)
}

// TestManySections writes an object with more than 65,280 sections
// (extended section numbering).
func TestManySections(t *testing.T) {
	const n = 70000
	m := NewModule(Options{})
	var last *Symbol
	for i := range n {
		last = m.DeclareData(fmt.Sprintf("d%d", i), Local, Default)
		m.DefineData(last, DataDef{Bytes: []byte{byte(i), byte(i >> 8), byte(i >> 16), 0, 0, 0, 0, 0}, Align: 8, Writable: true})
	}
	printf := m.DeclareFunc("printf", sigPrintf, Global, Default)
	fmtD := cstring(t, m, "fmt_d", "%lld\n")
	mainSym := m.DeclareFunc("main", sigMain, Global, Default)
	fb := m.NewFunction(mainSym)
	printI64(t, fb, printf, fmtD, fb.Load(I64, fb.SymbolAddr(last, 0), 0))
	printI64(t, fb, printf, fmtD, fb.Load(I64, fb.SymbolAddr(m.Lookup("d65300"), 0), 0))
	fb.Return(fb.Iconst(I32, 0))
	finish(t, fb)
	p := newProgram(t)
	p.addModule(m)
	p.expect(fmt.Sprintf("%d\n%d\n", n-1, 65300), 0)
}

// TestRedeclaration declares locally defined symbols a second time as
// imports with other visibilities (extern blocks naming #[no_mangle]
// items), before and after the definition.
func TestRedeclaration(t *testing.T) {
	m := NewModule(Options{})
	printf := m.DeclareFunc("printf", sigPrintf, Global, Default)
	fmtD := cstring(t, m, "fmt_dd", "%lld %lld %lld\n")
	sigI := NewSignature(CCall, nil, []Type{I64}, false)
	// Import first, definition second.
	impFn := m.DeclareFunc("exported_fn", sigI, Global, Default)
	defFn := m.DeclareFunc("exported_fn", sigI, Global, Hidden)
	// Definition first, import second.
	defData := m.DeclareData("EXPORTED", Global, Hidden)
	impData := m.DeclareData("EXPORTED", Global, Default)
	weak := m.DeclareData("WEAKLY", Weak, Default)
	if impFn != defFn || impData != defData || m.DeclareData("WEAKLY", Global, Protected) != weak {
		t.Fatal("redeclarations returned different symbols")
	}
	if defFn.Visibility() != Hidden || defData.Visibility() != Hidden || weak.Visibility() != Protected || weak.Linkage() != Weak {
		t.Fatalf("merged attributes: %v %v %v %v", defFn.Visibility(), defData.Visibility(), weak.Visibility(), weak.Linkage())
	}
	m.DefineData(defData, DataDef{Bytes: []byte{7, 0, 0, 0, 0, 0, 0, 0}, Align: 8})
	m.DefineData(weak, DataDef{Bytes: []byte{9, 0, 0, 0, 0, 0, 0, 0}, Align: 8})
	{
		fb := m.NewFunction(defFn)
		fb.Return(fb.Iconst(I64, 8))
		finish(t, fb)
	}
	mainSym := m.DeclareFunc("main", sigMain, Global, Default)
	fb := m.NewFunction(mainSym)
	fb.Call(printf, fb.SymbolAddr(fmtD, 0), fb.Load(I64, fb.SymbolAddr(impData, 0), 0), fb.Call(impFn)[0], fb.Load(I64, fb.SymbolAddr(weak, 0), 0))
	fb.Return(fb.Iconst(I32, 0))
	finish(t, fb)
	func() {
		defer func() {
			if recover() == nil {
				t.Error("Local/Global redeclaration accepted")
			}
		}()
		m.DeclareData("EXPORTED", Local, Default)
	}()
	p := newProgram(t)
	p.addModule(m)
	p.expect("7 8 9\n", 0)
	out, err := exec.Command("readelf", "-sW", p.objs[0]).CombinedOutput()
	if err == nil && !strings.Contains(string(out), "HIDDEN") {
		t.Errorf("merged hidden visibility missing:\n%s", out)
	}
}

// vaArg reads the next variadic argument of type t from the va_list at ap,
// as rustc's emit_x86_64_sysv64_va_arg does.
func vaArg(fb *FunctionBuilder, ap Value, t Type) Value {
	offField, limit, step := int64(0), int64(48), int64(8)
	if t.IsFloat() {
		offField, limit, step = 4, 176, 16
	}
	res := fb.DeclareVar(t)
	inReg, inMem, join := fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock()
	off := fb.Load(I32, ap, offField)
	fb.Brif(fb.Icmp(IntULt, off, fb.Iconst(I32, limit)), inReg, inMem)
	fb.SwitchToBlock(inReg)
	addr := fb.IntToPtr(fb.Iadd(fb.PtrToInt(fb.Load(Ptr, ap, 16)), fb.Uextend(I64, off)))
	fb.Def(res, fb.Load(t, addr, 0))
	fb.Store(fb.Iadd(off, fb.Iconst(I32, step)), ap, offField)
	fb.Jump(join)
	fb.SwitchToBlock(inMem)
	ov := fb.Load(Ptr, ap, 8)
	fb.Def(res, fb.Load(t, ov, 0))
	fb.Store(fb.IntToPtr(fb.Iadd(fb.PtrToInt(ov), fb.Iconst(I64, 8))), ap, 8)
	fb.Jump(join)
	fb.SwitchToBlock(join)
	return fb.Use(res)
}

// TestVariadicDefinition defines C-variadic functions through the builder
// and calls them from C: one forwards its va_list to vprintf (checking the
// va_list layout against glibc), one reads its arguments with vaArg.
func TestVariadicDefinition(t *testing.T) {
	m := NewModule(Options{})
	vprintf := m.DeclareFunc("vprintf", NewSignature(CCall, []Param{Scalar(Ptr), Scalar(Ptr)}, []Type{I32}, false), Global, Default)
	// int gen_printf(const char *fmt, ...)
	gp := m.DeclareFunc("gen_printf", NewSignature(CCall, []Param{Scalar(Ptr)}, []Type{I32}, true), Global, Default)
	{
		fb := m.NewFunction(gp)
		ap := fb.StackAddr(fb.CreateStackSlot(24, 8), 0)
		fb.VaStart(ap)
		fb.Return(fb.Call(vprintf, fb.Params()[0], ap)[0])
		finish(t, fb)
	}
	// double gen_sum(long tag, struct Big b, struct P p, const char *kinds, ...):
	// named params in registers, on the stack and as a pair; kinds is a
	// string of 'i'/'d' describing the variadic arguments.
	sigSum := NewSignature(CCall, []Param{Scalar(I64), Memory(24, 8), Pair(I64, F64, 0), Scalar(Ptr)}, []Type{F64}, true)
	gs := m.DeclareFunc("gen_sum", sigSum, Global, Default)
	{
		fb := m.NewFunction(gs)
		p := fb.Params()
		ap := fb.StackAddr(fb.CreateStackSlot(24, 8), 0)
		fb.VaStart(ap)
		acc := fb.DeclareVar(F64)
		k := fb.DeclareVar(Ptr)
		named := fb.FcvtFromSint(F64, fb.Iadd(fb.Iadd(p[0], fb.Load(I64, p[1], 16)), p[2]))
		fb.Def(acc, fb.Fadd(named, p[3]))
		fb.Def(k, p[4])
		head, isInt, isDbl, next, done := fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock(), fb.CreateBlock()
		fb.Jump(head)
		fb.SwitchToBlock(head)
		c := fb.Load(I8, fb.Use(k), 0)
		fb.Switch(c, []SwitchCase{{'i', isInt}, {'d', isDbl}}, done)
		fb.SwitchToBlock(isInt)
		fb.Def(acc, fb.Fadd(fb.Use(acc), fb.FcvtFromSint(F64, vaArg(fb, ap, I64))))
		fb.Jump(next)
		fb.SwitchToBlock(isDbl)
		fb.Def(acc, fb.Fadd(fb.Use(acc), vaArg(fb, ap, F64)))
		fb.Jump(next)
		fb.SwitchToBlock(next)
		fb.Def(k, fb.IntToPtr(fb.Iadd(fb.PtrToInt(fb.Use(k)), fb.Iconst(I64, 1))))
		fb.Jump(head)
		fb.SwitchToBlock(done)
		fb.Return(fb.Use(acc))
		finish(t, fb)
	}
	p := newProgram(t)
	p.addModule(m)
	p.addC(`
#include <stdio.h>
struct Big { long a, b, c; };
int gen_printf(const char *fmt, ...);
double gen_sum(long tag, struct Big b, long pa, double pb, const char *kinds, ...);
int main(void) {
	gen_printf("%d %s %.2f %ld %d %d %d %d %g %g %g %g %g %g %g %g %g %g\n", -5, "str", 2.5, 1L << 40, 1, 2, 3, 4,
		0.5, 1.5, 2.5, 3.5, 4.5, 5.5, 6.5, 7.5, 8.5, 9.5);
	struct Big b = { 0, 0, 100 };
	printf("%g\n", gen_sum(1, b, 10, 0.25, "", 0));
	printf("%g\n", gen_sum(1, b, 10, 0.25, "ididid", 1L, 0.5, 2L, 1.5, 3L, 2.5));
	printf("%g\n", gen_sum(1, b, 10, 0.25, "iiiiiiiidddddddddd", 1L, 2L, 3L, 4L, 5L, 6L, 7L, 8L,
		0.5, 0.5, 0.5, 0.5, 0.5, 0.5, 0.5, 0.5, 0.5, 100.0));
	return 0;
}
`)
	p.expect("-5 str 2.50 1099511627776 1 2 3 4 0.5 1.5 2.5 3.5 4.5 5.5 6.5 7.5 8.5 9.5\n111.25\n121.75\n251.75\n", 0)
}

// TestFuncDataRedeclaration declares functions also as weak data imports
// (std's weak! statics naming a function the program interposes), before
// and after the function.
func TestFuncDataRedeclaration(t *testing.T) {
	m := NewModule(Options{})
	printf := m.DeclareFunc("printf", sigPrintf, Global, Default)
	fmtD := cstring(t, m, "fmt_d", "%lld\n")
	sigI := NewSignature(RustCall, nil, []Type{I64}, false)
	sigC := NewSignature(CCall, nil, []Type{I64}, false)
	mainSym := m.DeclareFunc("main", sigMain, Global, Default)
	fb := m.NewFunction(mainSym)

	// Data first: references made before the function is declared.
	d := m.DeclareData("interposed", Weak, Default)
	cell := m.DeclareData("cell", Local, Default)
	if err := m.DefineData(cell, DataDef{Size: 8, Align: 8, Relocs: []DataReloc{{0, d, 0}}}); err != nil {
		t.Fatal(err)
	}
	early := fb.SymbolAddr(d, 0)
	f := m.DeclareFunc("interposed", sigI, Global, Default)
	if f == d || f.Linkage() != Global {
		t.Fatalf("function did not replace the data import")
	}
	if err := m.DefineData(d, DataDef{Size: 8, Align: 8}); err == nil || !strings.Contains(err.Error(), "redeclared as a function") {
		t.Errorf("DefineData of replaced import: %v", err)
	}
	// Function first.
	g := m.DeclareFunc("g_fn", sigC, Global, Hidden)
	if m.DeclareData("g_fn", Weak, Default) != g {
		t.Errorf("data declaration of a function did not return it")
	}
	if err := m.DefineData(g, DataDef{Size: 8, Align: 8}); err == nil {
		t.Errorf("DefineData of a function accepted")
	}
	for _, s := range []*Symbol{f, g} {
		gfb := m.NewFunction(s)
		gfb.Return(gfb.Iconst(I64, int64(len(s.Name()))))
		finish(t, gfb)
	}
	printI64(t, fb, printf, fmtD, fb.CallIndirect(sigI, fb.Load(Ptr, fb.SymbolAddr(cell, 0), 0))[0])
	printI64(t, fb, printf, fmtD, fb.CallIndirect(sigI, early)[0])
	printI64(t, fb, printf, fmtD, fb.Icmp(IntEq, fb.PtrToInt(early), fb.PtrToInt(fb.SymbolAddr(f, 0))))
	printI64(t, fb, printf, fmtD, fb.CallIndirect(sigC, fb.SymbolAddr(m.DeclareData("g_fn", Weak, Default), 0))[0])
	fb.Return(fb.Iconst(I32, 0))
	finish(t, fb)
	p := newProgram(t)
	p.addModule(m)
	p.expect("10\n10\n1\n4\n", 0)
	if out, err := exec.Command("readelf", "-sW", p.objs[0]).CombinedOutput(); err == nil && strings.Count(string(out), " interposed\n") != 1 {
		t.Errorf("want one ELF symbol interposed:\n%s", out)
	}
}
