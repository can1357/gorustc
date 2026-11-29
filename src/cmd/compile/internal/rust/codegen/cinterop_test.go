package codegen

// End-to-end tests of the C ABI: Rust calling C helpers and C calling
// `extern "C"` Rust functions with small and large structs, __int128,
// narrow integer arguments, a qsort callback and variadic printf.
//
// The C helpers below are compiled with `cc -c -fPIC` at test time and
// linked in through w.extraObjs. Ground truth: the same helpers linked
// with this Rust program (rustc --edition 2024, -O and debug agree; each
// section is printed after a "== tag" line):
//
//	unsafe extern "C" {
//	    fn printf(f: *const u8, ...) -> i32;
//	    fn qsort(base: *mut u8, n: usize, size: usize, cmp: unsafe extern "C" fn(*const u8, *const u8) -> i32);
//	    fn c_s2i(s: S2I, k: i64) -> S2I;  fn c_d2(v: D2, k: f64) -> D2;  fn c_f3(v: F3, k: f32) -> F3;
//	    fn c_m(v: M, k: i64, e: f64) -> M;  fn c_b3(v: B3, k: u8) -> B3;  fn c_big(v: Big, k: i64) -> Big;
//	    fn c_i128(x: i64, a: i128, c: i64, d: i64, e: i64, b: i128) -> i128;
//	    fn c_ext(b: bool, u: u8, s: i16, c: i8);
//	    fn c_drive();  fn c_drive_i128();  fn c_drive_ext();
//	}
//	macro_rules! p { ($f:literal $(, $a:expr)*) => { unsafe { printf(concat!($f, "\0").as_ptr() $(, $a)*); } }; }
//	#[repr(C)] #[derive(Clone, Copy)] pub struct S2I { a: i64, b: i64 }
//	#[repr(C)] #[derive(Clone, Copy)] pub struct D2 { x: f64, y: f64 }
//	#[repr(C)] #[derive(Clone, Copy)] pub struct F3 { a: f32, b: f32, c: f32 }
//	#[repr(C)] #[derive(Clone, Copy)] pub struct M { i: i64, d: f64 }
//	#[repr(C)] #[derive(Clone, Copy)] pub struct B3 { a: u8, b: u8, c: u8 }
//	#[repr(C)] #[derive(Clone, Copy)] pub struct Big { a: i64, b: i64, c: i64, d: i32 }
//
// The Rust functions and main sections are quoted above each test.

import (
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

const ciHeader = `#include <stdio.h>
#include <stdint.h>
typedef struct { int64_t a, b; } S2I;
typedef struct { double x, y; } D2;
typedef struct { float a, b, c; } F3;
typedef struct { int64_t i; double d; } M;
typedef struct { uint8_t a, b, c; } B3;
typedef struct { int64_t a, b, c; int32_t d; } Big;
`

const ciCFuncs = `
S2I c_s2i(S2I s, int64_t k) { S2I r = { s.a + k, s.b * k }; return r; }
D2 c_d2(D2 v, double k) { D2 r = { v.x * k, v.y - k }; return r; }
F3 c_f3(F3 v, float k) { F3 r = { v.a + k, v.b * k, v.c - k }; return r; }
M c_m(M v, int64_t k, double e) { M r = { v.i * k, v.d + e }; return r; }
B3 c_b3(B3 v, uint8_t k) { B3 r = { v.a + k, v.b ^ k, v.c - k }; return r; }
Big c_big(Big v, int64_t k) { Big r = { v.a + k, v.b + 2 * k, v.c + 3 * k, v.d * 2 }; return r; }
`

const ciDrive = `
extern S2I rs_s2i(S2I s, int64_t k);
extern D2 rs_d2(D2 v, double k);
extern F3 rs_f3(F3 v, float k);
extern M rs_m(M v, int64_t k, double e);
extern B3 rs_b3(B3 v, uint8_t k);
extern Big rs_big(Big v, int64_t k);
void c_drive(void) {
	S2I s = rs_s2i((S2I){5, -6}, 7);
	printf("rs_s2i %lld %lld\n", (long long)s.a, (long long)s.b);
	D2 d = rs_d2((D2){1.5, -2.25}, 4.0);
	printf("rs_d2 %g %g\n", d.x, d.y);
	F3 f = rs_f3((F3){1.5f, 2.5f, -3.5f}, 2.0f);
	printf("rs_f3 %g %g %g\n", f.a, f.b, f.c);
	M m = rs_m((M){-9, 0.5}, 3, 0.25);
	printf("rs_m %lld %g\n", (long long)m.i, m.d);
	B3 b = rs_b3((B3){250, 0x0f, 3}, 10);
	printf("rs_b3 %u %u %u\n", b.a, b.b, b.c);
	Big g = rs_big((Big){1, 2, 3, 4}, 100);
	printf("rs_big %lld %lld %lld %d\n", (long long)g.a, (long long)g.b, (long long)g.c, g.d);
}
`

const ciI128 = `
__int128 c_i128(int64_t x, __int128 a, int64_t c, int64_t d, int64_t e, __int128 b) { return a * x + b + c + d + e; }
extern __int128 rs_i128(int64_t x, __int128 a, int64_t c, int64_t d, int64_t e, __int128 b);
void c_drive_i128(void) {
	__int128 r = rs_i128(3, ((__int128)1 << 100) + 5, 1, 2, 3, -((__int128)7 << 64));
	printf("rs_i128 %016llx%016llx\n", (unsigned long long)((unsigned __int128)r >> 64), (unsigned long long)r);
}
`

const ciExt = `
void c_ext(int b, int u, int s, int c) { printf("c_ext %08x %08x %08x %08x\n", b, u, s, c); }
extern int32_t rs_ext(_Bool b, uint8_t u, int16_t s, int8_t c);
void c_drive_ext(void) { printf("rs_ext %d\n", rs_ext(1, 200, -2, -128)); }
`

// ciCompile compiles C source into an object linked with w's program.
func ciCompile(t *testing.T, w *world, src string) {
	t.Helper()
	dir := t.TempDir()
	c, o := filepath.Join(dir, "helper.c"), filepath.Join(dir, "helper.o")
	if err := os.WriteFile(c, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cc", "-c", "-O2", "-fPIC", "-o", o, c).CombinedOutput(); err != nil {
		t.Fatalf("cc: %v\n%s", err, out)
	}
	w.extraObjs = append(w.extraObjs, o)
}

// ciTypes are the repr(C) structs shared with the C helpers.
type ciTypes struct {
	S2I, D2, F3, M, B3, Big *ty.Ty
}

func newCITypes(w *world) ciTypes {
	c := ty.ReprOptions{Flags: ty.ReprC}
	I64, F64, F32, U8, I32 := ty.Types.I64, ty.Types.F64, ty.Types.F32, ty.Types.U8, ty.Types.I32
	return ciTypes{
		S2I: w.structTy("S2I", c, I64, I64), D2: w.structTy("D2", c, F64, F64), F3: w.structTy("F3", c, F32, F32, F32),
		M: w.structTy("M", c, I64, F64), B3: w.structTy("B3", c, U8, U8, U8), Big: w.structTy("Big", c, I64, I64, I64, I32),
	}
}

// ciAgg returns the aggregate rvalue `T { ops.. }` of struct type t.
func ciAgg(t *ty.Ty, ops ...mir.Operand) mir.Rvalue {
	return &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggAdt, Def: t.AdtDef().Did, ActiveField: mir.NoField}, Operands: ops}
}

// ciFields returns the field types of (non-generic) struct t.
func ciFields(w *world, t *ty.Ty) []*ty.Ty {
	v := t.AdtDef().Variants[0]
	out := make([]*ty.Ty, len(v.Fields))
	for i, f := range v.Fields {
		out[i] = w.tcx.TypeOf(f.Did)
	}
	return out
}

// ciStructFn defines `extern "C" fn name(v: T, extra..) -> T` returning
// `T { body(i, v.i, extra..) for each field i }`.
func ciStructFn(w *world, printf base.DefId, name string, T *ty.Ty, extra []*ty.Ty, body func(s *scB, i int, f mir.Operand, ft *ty.Ty, extra []mir.Operand) mir.Operand) base.DefId {
	d := w.fnDecl(name, ty.AbiC, T, append([]*ty.Ty{T}, extra...)...)
	s := w.scBody(printf, T, append([]*ty.Ty{T}, extra...)...)
	var ex []mir.Operand
	for i := range extra {
		ex = append(ex, cp(s.arg(i+1)))
	}
	var ops []mir.Operand
	for i, ft := range ciFields(w, T) {
		ops = append(ops, body(s, i, cp(s.arg(0), fld(i, ft)), ft, ex))
	}
	s.assign(s.cur(), pl(0), ciAgg(T, ops...))
	s.finishRet(d)
	return d
}

// TestCInteropRustCallsC: Rust passes and receives by value structs of
// every SysV class: two INTEGER eightbytes, two SSE, {f32,f32,f32}, mixed
// INTEGER+SSE, a 3-byte struct and a 28-byte MEMORY struct (byval + sret).
//
//	p!("== rcallc\n");
//	let s = c_s2i(bb(S2I { a: 10, b: 20 }), bb(3)); p!("c_s2i %lld %lld\n", s.a, s.b);
//	let d = c_d2(bb(D2 { x: 0.5, y: 8.0 }), bb(3.0)); p!("c_d2 %g %g\n", d.x, d.y);
//	let f = c_f3(bb(F3 { a: 1.0, b: 2.0, c: 3.0 }), bb(0.5)); p!("c_f3 %g %g %g\n", f.a as f64, f.b as f64, f.c as f64);
//	let m = c_m(bb(M { i: 7, d: 1.25 }), bb(-2), bb(10.0)); p!("c_m %lld %g\n", m.i, m.d);
//	let b = c_b3(bb(B3 { a: 1, b: 2, c: 3 }), bb(0xff)); p!("c_b3 %u %u %u\n", b.a as u32, b.b as u32, b.c as u32);
//	let g = c_big(bb(Big { a: 10, b: 20, c: 30, d: 40 }), bb(5)); p!("c_big %lld %lld %lld %d\n", g.a, g.b, g.c, g.d);
func TestCInteropRustCallsC(t *testing.T) {
	w := newWorld(t)
	ciCompile(t, w, ciHeader+ciCFuncs)
	printf := w.printfDecl()
	ct := newCITypes(w)
	I64, F64, F32, U8, U32, I32 := ty.Types.I64, ty.Types.F64, ty.Types.F32, ty.Types.U8, ty.Types.U32, ty.Types.I32
	cS2I := w.foreignFn("c_s2i", false, ct.S2I, ct.S2I, I64)
	cD2 := w.foreignFn("c_d2", false, ct.D2, ct.D2, F64)
	cF3 := w.foreignFn("c_f3", false, ct.F3, ct.F3, F32)
	cM := w.foreignFn("c_m", false, ct.M, ct.M, I64, F64)
	cB3 := w.foreignFn("c_b3", false, ct.B3, ct.B3, U8)
	cBig := w.foreignFn("c_big", false, ct.Big, ct.Big, I64)
	main := w.cMain()
	s := w.scBody(printf, I32)
	call := func(f base.DefId, T *ty.Ty, fields []mir.Operand, extra ...mir.Operand) mir.Local {
		v := s.let(T, ciAgg(T, fields...))
		r := s.tmp(T)
		next := s.bb()
		s.call(s.cur(), w.fnOp(f), pl(r), next, append([]mir.Operand{mv(v)}, extra...)...)
		s.p.cur = next
		return r
	}
	f64of := func(o mir.Operand) mir.Operand { return s.cast(mir.CastFloatToFloat, o, F64) }
	u32of := func(o mir.Operand) mir.Operand { return s.cast(mir.CastIntToInt, o, U32) }
	s.printf("== rcallc\n")
	r := call(cS2I, ct.S2I, []mir.Operand{ci(I64, 10), ci(I64, 20)}, ci(I64, 3))
	s.printf("c_s2i %lld %lld\n", cp(r, fld(0, I64)), cp(r, fld(1, I64)))
	r = call(cD2, ct.D2, []mir.Operand{cf64(0.5), cf64(8)}, cf64(3))
	s.printf("c_d2 %g %g\n", cp(r, fld(0, F64)), cp(r, fld(1, F64)))
	r = call(cF3, ct.F3, []mir.Operand{cf32(1), cf32(2), cf32(3)}, cf32(0.5))
	s.printf("c_f3 %g %g %g\n", f64of(cp(r, fld(0, F32))), f64of(cp(r, fld(1, F32))), f64of(cp(r, fld(2, F32))))
	r = call(cM, ct.M, []mir.Operand{ci(I64, 7), cf64(1.25)}, ci(I64, -2), cf64(10))
	s.printf("c_m %lld %g\n", cp(r, fld(0, I64)), cp(r, fld(1, F64)))
	r = call(cB3, ct.B3, []mir.Operand{ci(U8, 1), ci(U8, 2), ci(U8, 3)}, ci(U8, 0xff))
	s.printf("c_b3 %u %u %u\n", u32of(cp(r, fld(0, U8))), u32of(cp(r, fld(1, U8))), u32of(cp(r, fld(2, U8))))
	r = call(cBig, ct.Big, []mir.Operand{ci(I64, 10), ci(I64, 20), ci(I64, 30), ci(I32, 40)}, ci(I64, 5))
	s.printf("c_big %lld %lld %lld %d\n", cp(r, fld(0, I64)), cp(r, fld(1, I64)), cp(r, fld(2, I64)), cp(r, fld(3, I32)))
	s.finishMain(main, 0)
	w.expect(`== rcallc
c_s2i 13 60
c_d2 1.5 5
c_f3 1.5 1 2.5
c_m -14 11.25
c_b3 0 253 4
c_big 15 30 45 80
`, 0)
}

// TestCInteropCCallsRust: C calls `extern "C"` Rust functions with the
// same struct classes (the Rust side receives byval/sret pointers and
// register pieces).
//
//	#[unsafe(no_mangle)] pub extern "C" fn rs_s2i(s: S2I, k: i64) -> S2I { S2I { a: s.a + k, b: s.b * k } }
//	#[unsafe(no_mangle)] pub extern "C" fn rs_d2(v: D2, k: f64) -> D2 { D2 { x: v.x * k, y: v.y - k } }
//	#[unsafe(no_mangle)] pub extern "C" fn rs_f3(v: F3, k: f32) -> F3 { F3 { a: v.a + k, b: v.b * k, c: v.c - k } }
//	#[unsafe(no_mangle)] pub extern "C" fn rs_m(v: M, k: i64, e: f64) -> M { M { i: v.i * k, d: v.d + e } }
//	#[unsafe(no_mangle)] pub extern "C" fn rs_b3(v: B3, k: u8) -> B3 { B3 { a: v.a.wrapping_add(k), b: v.b ^ k, c: v.c.wrapping_sub(k) } }
//	#[unsafe(no_mangle)] pub extern "C" fn rs_big(v: Big, k: i64) -> Big { Big { a: v.a + k, b: v.b + 2 * k, c: v.c + 3 * k, d: v.d * 2 } }
//	main: p!("== ccallr\n"); c_drive();
func TestCInteropCCallsRust(t *testing.T) {
	w := newWorld(t)
	ciCompile(t, w, ciHeader+ciDrive)
	printf := w.printfDecl()
	ct := newCITypes(w)
	I64, F64, F32, U8, I32 := ty.Types.I64, ty.Types.F64, ty.Types.F32, ty.Types.U8, ty.Types.I32
	ciStructFn(w, printf, "rs_s2i", ct.S2I, []*ty.Ty{I64}, func(s *scB, i int, f mir.Operand, ft *ty.Ty, ex []mir.Operand) mir.Operand {
		return s.bin([]mir.BinOp{mir.BinAdd, mir.BinMul}[i], ft, f, ex[0])
	})
	ciStructFn(w, printf, "rs_d2", ct.D2, []*ty.Ty{F64}, func(s *scB, i int, f mir.Operand, ft *ty.Ty, ex []mir.Operand) mir.Operand {
		return s.bin([]mir.BinOp{mir.BinMul, mir.BinSub}[i], ft, f, ex[0])
	})
	ciStructFn(w, printf, "rs_f3", ct.F3, []*ty.Ty{F32}, func(s *scB, i int, f mir.Operand, ft *ty.Ty, ex []mir.Operand) mir.Operand {
		return s.bin([]mir.BinOp{mir.BinAdd, mir.BinMul, mir.BinSub}[i], ft, f, ex[0])
	})
	ciStructFn(w, printf, "rs_m", ct.M, []*ty.Ty{I64, F64}, func(s *scB, i int, f mir.Operand, ft *ty.Ty, ex []mir.Operand) mir.Operand {
		if i == 0 {
			return s.bin(mir.BinMul, ft, f, ex[0])
		}
		return s.bin(mir.BinAdd, ft, f, ex[1])
	})
	ciStructFn(w, printf, "rs_b3", ct.B3, []*ty.Ty{U8}, func(s *scB, i int, f mir.Operand, ft *ty.Ty, ex []mir.Operand) mir.Operand {
		return s.bin([]mir.BinOp{mir.BinAdd, mir.BinBitXor, mir.BinSub}[i], ft, f, ex[0])
	})
	ciStructFn(w, printf, "rs_big", ct.Big, []*ty.Ty{I64}, func(s *scB, i int, f mir.Operand, ft *ty.Ty, ex []mir.Operand) mir.Operand {
		if i == 3 {
			return s.bin(mir.BinMul, ft, f, ci(I32, 2))
		}
		return s.bin(mir.BinAdd, ft, f, s.bin(mir.BinMul, I64, ci(I64, int64(i+1)), ex[0]))
	})
	drive := w.foreignFn("c_drive", false, ty.Types.Unit)
	main := w.cMain()
	s := w.scBody(printf, I32)
	s.printf("== ccallr\n")
	s.callFn(drive, ty.Types.Unit)
	s.finishMain(main, 0)
	w.expect(`== ccallr
rs_s2i 12 -42
rs_d2 6 -6.25
rs_f3 3.5 5 -5.5
rs_m -27 0.75
rs_b3 4 5 249
rs_big 101 202 303 8
`, 0)
}

// TestCInteropI128: __int128 arguments in registers and (the last one,
// with no register pair left) on the stack, and __int128 returns, in both
// directions.
//
//	#[unsafe(no_mangle)] pub extern "C" fn rs_i128(x: i64, a: i128, c: i64, d: i64, e: i64, b: i128) -> i128 {
//	    a.wrapping_mul(x as i128).wrapping_add(b).wrapping_add(c as i128).wrapping_add(d as i128).wrapping_add(e as i128)
//	}
//	main: p!("== i128\n");
//	    let r = c_i128(bb(-2), bb((1 << 70) + 9), bb(10), bb(20), bb(30), bb(-(1 << 65)));
//	    p!("c_i128 %016llx%016llx\n", ((r as u128) >> 64) as u64, r as u64);
//	    c_drive_i128();
func TestCInteropI128(t *testing.T) {
	w := newWorld(t)
	ciCompile(t, w, ciHeader+ciI128)
	printf := w.printfDecl()
	I64, I128, U128, U64, U32, I32 := ty.Types.I64, ty.Types.I128, ty.Types.U128, ty.Types.U64, ty.Types.U32, ty.Types.I32
	params := []*ty.Ty{I64, I128, I64, I64, I64, I128}
	rs := w.fnDecl("rs_i128", ty.AbiC, I128, params...)
	{
		s := w.scBody(printf, I128, params...)
		wide := func(o mir.Operand) mir.Operand { return s.cast(mir.CastIntToInt, o, I128) }
		r := s.bin(mir.BinMul, I128, cp(s.arg(1)), wide(cp(s.arg(0))))
		r = s.bin(mir.BinAdd, I128, r, cp(s.arg(5)))
		for _, i := range []int{2, 3, 4} {
			r = s.bin(mir.BinAdd, I128, r, wide(cp(s.arg(i))))
		}
		s.assign(s.cur(), pl(0), use_(r))
		s.finishRet(rs)
	}
	cI128 := w.foreignFn("c_i128", false, I128, params...)
	drive := w.foreignFn("c_drive_i128", false, ty.Types.Unit)
	main := w.cMain()
	s := w.scBody(printf, I32)
	s.printf("== i128\n")
	r := s.callFn(cI128, I128, ci(I64, -2), cu128(I128, 1<<6, 9), ci(I64, 10), ci(I64, 20), ci(I64, 30), cu128(I128, ^uint64(1), 0))
	u := s.cast(mir.CastIntToInt, r, U128)
	s.printf("c_i128 %016llx%016llx\n", s.cast(mir.CastIntToInt, s.bin(mir.BinShr, U128, u, ci(U32, 64)), U64), s.cast(mir.CastIntToInt, r, U64))
	s.callFn(drive, ty.Types.Unit)
	s.finishMain(main, 0)
	w.expect(`== i128
c_i128 ffffffffffffff7e000000000000002a
rs_i128 0000002ffffffff90000000000000015
`, 0)
}

// TestCInteropExtension: bool/u8/i16/i8 arguments are zero/sign extended
// to 32 bits by the Rust caller (the C callee reads them as int), and
// received correctly by a Rust callee.
//
//	#[unsafe(no_mangle)] pub extern "C" fn rs_ext(b: bool, u: u8, s: i16, c: i8) -> i32 { b as i32 + u as i32 * 10 + s as i32 * 1000 + c as i32 * 100000 }
//	main: p!("== ext\n"); c_ext(bb(true), bb(200), bb(-2), bb(-128)); c_drive_ext();
func TestCInteropExtension(t *testing.T) {
	w := newWorld(t)
	ciCompile(t, w, ciHeader+ciExt)
	printf := w.printfDecl()
	Bool, U8, I16, I8, I32 := ty.Types.Bool, ty.Types.U8, ty.Types.I16, ty.Types.I8, ty.Types.I32
	rs := w.fnDecl("rs_ext", ty.AbiC, I32, Bool, U8, I16, I8)
	{
		s := w.scBody(printf, I32, Bool, U8, I16, I8)
		r := s.cast(mir.CastIntToInt, cp(s.arg(0)), I32)
		for i, k := range []int64{10, 1000, 100000} {
			r = s.bin(mir.BinAdd, I32, r, s.bin(mir.BinMul, I32, s.cast(mir.CastIntToInt, cp(s.arg(i+1)), I32), ci(I32, k)))
		}
		s.assign(s.cur(), pl(0), use_(r))
		s.finishRet(rs)
	}
	cExt := w.foreignFn("c_ext", false, ty.Types.Unit, Bool, U8, I16, I8)
	drive := w.foreignFn("c_drive_ext", false, ty.Types.Unit)
	main := w.cMain()
	s := w.scBody(printf, I32)
	s.printf("== ext\n")
	s.callFn(cExt, ty.Types.Unit, cbool(true), ci(U8, 200), ci(I16, -2), ci(I8, -128))
	s.callFn(drive, ty.Types.Unit)
	s.finishMain(main, 0)
	w.expect(`== ext
c_ext 00000001 000000c8 fffffffe ffffff80
rs_ext -12799999
`, 0)
}

// TestCInteropQsort: libc qsort with a Rust `extern "C"` comparator
// passed as a fn pointer (ReifyFnPointer).
//
//	pub unsafe extern "C" fn cmp_i32(a: *const u8, b: *const u8) -> i32 { unsafe { (*(a as *const i32)).cmp(&*(b as *const i32)) as i8 as i32 } }
//	main: p!("== qsort\n");
//	    let mut arr = [5i32, -3, 99, 0, 42, -100, 7];
//	    qsort(arr.as_mut_ptr() as *mut u8, 7, 4, cmp_i32);
//	    p!("%d %d %d %d %d %d %d\n", arr[0], arr[1], arr[2], arr[3], arr[4], arr[5], arr[6]);
func TestCInteropQsort(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	I32, I8, U8, Usize := ty.Types.I32, ty.Types.I8, ty.Types.U8, ty.Types.Usize
	vp := ty.NewImmPtr(U8)
	cmpSig := ty.NewFnSig([]*ty.Ty{vp, vp}, I32, false, ty.Unsafe, ty.AbiC)
	cmpT := ty.NewFnPtr(cmpSig)
	cmp := w.fnDecl("cmp_i32", ty.AbiC, I32, vp, vp)
	w.mu.Lock()
	w.sigs[cmp] = cmpSig
	w.mu.Unlock()
	{
		s := w.scBody(printf, I32, vp, vp)
		a := s.let(ty.NewImmPtr(I32), &mir.Cast{Kind: mir.SimpleCast(mir.CastPtrToPtr), Operand: cp(s.arg(0)), Ty: ty.NewImmPtr(I32)})
		b := s.let(ty.NewImmPtr(I32), &mir.Cast{Kind: mir.SimpleCast(mir.CastPtrToPtr), Operand: cp(s.arg(1)), Ty: ty.NewImmPtr(I32)})
		s.assign(s.cur(), pl(0), &mir.Cast{Kind: mir.SimpleCast(mir.CastIntToInt), Operand: s.bin(mir.BinCmp, I8, cp(a, deref), cp(b, deref)), Ty: I32})
		s.finishRet(cmp)
	}
	qsort := w.foreignFn("qsort", false, ty.Types.Unit, ty.NewMutPtr(U8), Usize, Usize, cmpT)
	main := w.cMain()
	s := w.scBody(printf, I32)
	s.printf("== qsort\n")
	vals := []int64{5, -3, 99, 0, 42, -100, 7}
	var ops []mir.Operand
	for _, v := range vals {
		ops = append(ops, ci(I32, v))
	}
	arrT := ty.NewArrayUsize(I32, uint64(len(vals)))
	arr := s.let(arrT, &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggArray, Ty: I32}, Operands: ops})
	p := s.let(ty.NewMutPtr(arrT), &mir.RawPtr{Kind: mir.RawPtrMut, Place: pl(arr)})
	base_ := s.cast(mir.CastPtrToPtr, cp(p), ty.NewMutPtr(U8))
	fp := s.coerce(ty.ReifyFnPointer, w.fnOp(cmp), cmpT)
	s.callFn(qsort, ty.Types.Unit, base_, ci(Usize, int64(len(vals))), ci(Usize, 4), fp)
	var els []mir.Operand
	for i := range vals {
		els = append(els, cp(arr, mir.ConstantIndexElem(uint64(i), uint64(len(vals)), false)))
	}
	s.printf("%d %d %d %d %d %d %d\n", els...)
	s.finishMain(main, 0)
	w.expect("== qsort\n-100 -3 0 5 7 42 99\n", 0)
}

// TestCInteropVariadic: printf with integers, doubles (more than the 8
// SSE argument registers), pointers (incl. null) and i64 mixes, so that
// both register and stack variadic arguments are used.
//
//	p!("== variadic\n");
//	p!("%d %.3f %s %p %lld %c %u %f %f %f %f %f %f %f %f %f %d %lld %s %ld %g\n",
//	    bb(-42i32), bb(3.14159f64), c"str".as_ptr(), std::ptr::null::<u8>(), bb(i64::MIN), bb(65i32), bb(u32::MAX),
//	    bb(1.0f64), bb(2.0f64), bb(3.0f64), bb(4.0f64), bb(5.0f64), bb(6.0f64), bb(7.0f64), bb(8.0f64), bb(9.5f64),
//	    bb(7i32), bb(1i64 << 40), c"tail".as_ptr(), bb(-5i64), bb(1e300f64));
func TestCInteropVariadic(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	I32, I64, U32 := ty.Types.I32, ty.Types.I64, ty.Types.U32
	main := w.cMain()
	s := w.scBody(printf, I32)
	s.printf("== variadic\n")
	null := mir.ConstFromScalar(ty.NewImmPtr(ty.Types.U8), mir.NullPtr, base.Span{})
	args := []mir.Operand{ci(I32, -42), cf64(3.14159), w.cstr("str"), null, ci(I64, math.MinInt64), ci(I32, 65), ci(U32, math.MaxUint32)}
	for _, f := range []float64{1, 2, 3, 4, 5, 6, 7, 8, 9.5} {
		args = append(args, cf64(f))
	}
	args = append(args, ci(I32, 7), ci(I64, 1<<40), w.cstr("tail"), ci(I64, -5), cf64(1e300))
	s.printf("%d %.3f %s %p %lld %c %u %f %f %f %f %f %f %f %f %f %d %lld %s %ld %g\n", args...)
	s.finishMain(main, 0)
	w.expect("== variadic\n-42 3.142 str (nil) -9223372036854775808 A 4294967295 1.000000 2.000000 3.000000 4.000000 5.000000 6.000000 7.000000 8.000000 9.500000 7 1099511627776 tail -5 1e+300\n", 0)
}
