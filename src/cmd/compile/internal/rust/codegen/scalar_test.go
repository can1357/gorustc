package codegen

// End-to-end tests of scalar arithmetic, comparisons, casts and control
// flow. Expected outputs come from real rustc: each test keeps the Rust
// program that produced them (printing through libc printf with the same
// format strings, so the formatting is identical by construction).

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// scB is a body builder for straight-line code: statements are appended
// to the current block, and calls continue in a fresh block.
type scB struct {
	*bodyB
	p *printer
}

// scBody starts a body whose printf calls go to printf.
func (w *world) scBody(printf base.DefId, ret *ty.Ty, args ...*ty.Ty) *scB {
	b := w.body(ret, args...)
	return &scB{bodyB: b, p: b.printer(printf, b.bb())}
}

// cur returns the current block.
func (s *scB) cur() mir.BasicBlock { return s.p.cur }

// let assigns rv to a new temporary of type t.
func (s *scB) let(t *ty.Ty, rv mir.Rvalue) mir.Local {
	l := s.tmp(t)
	s.assign(s.p.cur, pl(l), rv)
	return l
}

// bin returns a copy of `a op b` (result type t).
func (s *scB) bin(op mir.BinOp, t *ty.Ty, a, b mir.Operand) mir.Operand {
	return cp(s.let(t, binop(op, a, b)))
}

// un returns a copy of `op a`.
func (s *scB) un(op mir.UnOp, t *ty.Ty, a mir.Operand) mir.Operand {
	return cp(s.let(t, &mir.UnaryOp{Op: op, Operand: a}))
}

// cast returns a copy of `a as t` with cast kind k.
func (s *scB) cast(k mir.CastKindTag, a mir.Operand, t *ty.Ty) mir.Operand {
	return cp(s.let(t, &mir.Cast{Kind: mir.SimpleCast(k), Operand: a, Ty: t}))
}

// coerce returns a copy of `a as t` through pointer coercion c.
func (s *scB) coerce(c ty.PointerCoercionKind, a mir.Operand, t *ty.Ty) mir.Operand {
	return cp(s.let(t, &mir.Cast{Kind: mir.PointerCoercionCast(ty.PointerCoercion{Kind: c}, mir.CoercionAsCast), Operand: a, Ty: t}))
}

// printf emits a printf call.
func (s *scB) printf(f string, args ...mir.Operand) { s.p.printf(f, args...) }

// callOp calls fn (a fn item constant or a fn pointer) and returns a copy
// of its result of type ret.
func (s *scB) callOp(fn mir.Operand, ret *ty.Ty, args ...mir.Operand) mir.Operand {
	d := s.tmp(ret)
	next := s.bb()
	s.call(s.p.cur, fn, pl(d), next, args...)
	s.p.cur = next
	return cp(d)
}

// callFn calls fn item d.
func (s *scB) callFn(d base.DefId, ret *ty.Ty, args ...mir.Operand) mir.Operand {
	return s.callOp(s.w.fnOp(d), ret, args...)
}

// finishRet returns from the current block and defines d.
func (s *scB) finishRet(d base.DefId) {
	s.ret(s.p.cur)
	s.w.define(d, s.finish(d))
}

// finishMain sets the exit code, returns and defines main.
func (s *scB) finishMain(d base.DefId, code int64) {
	s.assign(s.p.cur, pl(0), use_(ci(ty.Types.I32, code)))
	s.finishRet(d)
}

// widen casts an integer operand of type t to i64/u64 for printing
// (bools and chars to i32/u32).
func (s *scB) widen(o mir.Operand, t *ty.Ty) mir.Operand {
	switch t.Kind() {
	case ty.Bool:
		return s.cast(mir.CastIntToInt, o, ty.Types.I32)
	case ty.Char:
		return s.cast(mir.CastIntToInt, o, ty.Types.U32)
	case ty.Int:
		if t == ty.Types.I64 {
			return o
		}
		return s.cast(mir.CastIntToInt, o, ty.Types.I64)
	}
	if t == ty.Types.U64 {
		return o
	}
	return s.cast(mir.CastIntToInt, o, ty.Types.U64)
}

// scSizedLang declares the `Sized` lang item trait (with its trait_def),
// which layouts of pointers to unsized types need (is_sized query).
func scSizedLang(w *world) {
	d := w.newDef("Sized", base.DefTrait)
	w.setLang(middle.LangItemSized, d)
	middle.TraitDefQuery.ProvideFor(w.tcx, func(_ *middle.Ctxt, x base.DefId) *ty.TraitDef {
		if x != d {
			base.Bugf("test: no trait_def for %v", x)
		}
		return &ty.TraitDef{Def: d}
	})
}

// cf32 returns an f32 constant.
func cf32(v float32) mir.Operand {
	return mir.ConstFromScalar(ty.Types.F32, mir.ScalarFromUint(base.U128From64(uint64(math.Float32bits(v))), 4), base.Span{})
}

// cchar returns a char constant.
func cchar(c rune) mir.Operand {
	return mir.ConstFromScalar(ty.Types.Char, mir.ScalarFromChar(c), base.Span{})
}

// scIntTypes are the integer types below 128 bits by name.
var scIntTypes = map[string]*ty.Ty{
	"i8": ty.Types.I8, "i16": ty.Types.I16, "i32": ty.Types.I32, "i64": ty.Types.I64, "isize": ty.Types.Isize,
	"u8": ty.Types.U8, "u16": ty.Types.U16, "u32": ty.Types.U32, "u64": ty.Types.U64, "usize": ty.Types.Usize,
}

// ---------------------------------------------------------------------------
// Integer arithmetic at every width.

/* Ground truth (rustc --edition 2024, -O and debug agree):

use std::hint::black_box as bb;
unsafe extern "C" { fn printf(f: *const u8, ...) -> i32; }
macro_rules! ops {
    ($name:ident, $t:ty, $w:ty, $signed:expr) => {
        #[inline(never)]
        fn $name(a: $t, b: $t, s: u32, s8: u8, s64: i64) { unsafe {
            if $signed {
                printf(c"add %lld sub %lld mul %lld div %lld rem %lld\n".as_ptr().cast(), a.wrapping_add(b) as $w, a.wrapping_sub(b) as $w, a.wrapping_mul(b) as $w, a.wrapping_div(b) as $w, a.wrapping_rem(b) as $w);
                printf(c"and %lld or %lld xor %lld not %lld neg %lld\n".as_ptr().cast(), (a & b) as $w, (a | b) as $w, (a ^ b) as $w, (!a) as $w, (0 as $t).wrapping_sub(a) as $w);
                printf(c"shl %lld shr %lld shl8 %lld shr8 %lld shl64 %lld shr64 %lld\n".as_ptr().cast(), a.wrapping_shl(s) as $w, a.wrapping_shr(s) as $w, a.wrapping_shl(s8 as u32) as $w, a.wrapping_shr(s8 as u32) as $w, a.wrapping_shl(s64 as u32) as $w, a.wrapping_shr(s64 as u32) as $w);
            } else {
                printf(c"add %llu sub %llu mul %llu div %llu rem %llu\n".as_ptr().cast(), a.wrapping_add(b) as $w, a.wrapping_sub(b) as $w, a.wrapping_mul(b) as $w, a.wrapping_div(b) as $w, a.wrapping_rem(b) as $w);
                printf(c"and %llu or %llu xor %llu not %llu\n".as_ptr().cast(), (a & b) as $w, (a | b) as $w, (a ^ b) as $w, (!a) as $w);
                printf(c"shl %llu shr %llu shl8 %llu shr8 %llu shl64 %llu shr64 %llu\n".as_ptr().cast(), a.wrapping_shl(s) as $w, a.wrapping_shr(s) as $w, a.wrapping_shl(s8 as u32) as $w, a.wrapping_shr(s8 as u32) as $w, a.wrapping_shl(s64 as u32) as $w, a.wrapping_shr(s64 as u32) as $w);
            }
            printf(c"cmp eq%d ne%d lt%d le%d gt%d ge%d c%d\n".as_ptr().cast(), (a == b) as i32, (a != b) as i32, (a < b) as i32, (a <= b) as i32, (a > b) as i32, (a >= b) as i32, a.cmp(&b) as i8 as i32);
            let (r1, o1) = a.overflowing_add(b);
            let (r2, o2) = a.overflowing_sub(b);
            let (r3, o3) = a.overflowing_mul(b);
            if $signed {
                printf(c"ovf add %lld %d sub %lld %d mul %lld %d\n".as_ptr().cast(), r1 as $w, o1 as i32, r2 as $w, o2 as i32, r3 as $w, o3 as i32);
            } else {
                printf(c"ovf add %llu %d sub %llu %d mul %llu %d\n".as_ptr().cast(), r1 as $w, o1 as i32, r2 as $w, o2 as i32, r3 as $w, o3 as i32);
            }
        }}
    };
}
ops!(o_i8, i8, i64, true);  ... (i16 i32 i64 isize → i64; u8 u16 u32 u64 usize → u64, false)
const PAIRS: [(i64, i64); 6] = [(100, 27), (-128, 3), (-7, -2), (127, 127), (5, -128), (0x7fff_ffff_ffff_fff0, 0x1234_5678_9abc_def1)];
const SHIFTS: [(u32, u8, i64); 6] = [(3, 200, -1), (9, 7, 65), (31, 0, 1), (1, 63, -64), (0, 33, 15), (100, 255, 1000)];
macro_rules! run { ($f:ident, $t:ty, $tag:literal) => {
    unsafe { printf(concat!("== ", $tag, "\n\0").as_ptr()); }
    for (i, (a, b)) in PAIRS.iter().enumerate() {
        let (s, s8, s64) = SHIFTS[i];
        let (a, b) = (*a as $t, *b as $t);
        if b == 0 as $t { continue; }
        $f(bb(a), bb(b), bb(s), bb(s8), bb(s64));
    }
}; }
fn main() { run!(o_i8, i8, "i8"); ... for every type }
*/

var scIntPairs = [][2]int64{{100, 27}, {-128, 3}, {-7, -2}, {127, 127}, {5, -128}, {0x7fff_ffff_ffff_fff0, 0x1234_5678_9abc_def1}}
var scIntShifts = [][3]int64{{3, 200, -1}, {9, 7, 65}, {31, 0, 1}, {1, 63, -64}, {0, 33, 15}, {100, 255, 1000}}

// scIntOpsTest builds `fn ops(a: T, b: T, s: u32, s8: u8, s64: i64)`
// printing every integer operation, calls it with scIntPairs and compares
// with want.
func scIntOpsTest(t *testing.T, tag string, want string) {
	w := newWorld(t)
	printf := w.printfDecl()
	T := scIntTypes[tag]
	signed := T.Kind() == ty.Int
	I32, U8, U32, I64, I8, Bool := ty.Types.I32, ty.Types.U8, ty.Types.U32, ty.Types.I64, ty.Types.I8, ty.Types.Bool
	ops := w.fnDecl("ops", ty.AbiRust, ty.Types.Unit, T, T, U32, U8, I64)
	{
		s := w.scBody(printf, ty.Types.Unit, T, T, U32, U8, I64)
		a, b := cp(s.arg(0)), cp(s.arg(1))
		sh, sh8, sh64 := cp(s.arg(2)), cp(s.arg(3)), cp(s.arg(4))
		wd := func(o mir.Operand) mir.Operand { return s.widen(o, T) }
		bin := func(op mir.BinOp, x, y mir.Operand) mir.Operand { return wd(s.bin(op, T, x, y)) }
		cmp := func(op mir.BinOp) mir.Operand { return s.widen(s.bin(op, Bool, a, b), Bool) }
		f := "%lld"
		if !signed {
			f = "%llu"
		}
		fm := func(s string) string { return strings.ReplaceAll(s, "%s", f) }
		s.printf(fm("add %s sub %s mul %s div %s rem %s\n"), bin(mir.BinAdd, a, b), bin(mir.BinSub, a, b), bin(mir.BinMul, a, b), bin(mir.BinDiv, a, b), bin(mir.BinRem, a, b))
		if signed {
			s.printf(fm("and %s or %s xor %s not %s neg %s\n"), bin(mir.BinBitAnd, a, b), bin(mir.BinBitOr, a, b), bin(mir.BinBitXor, a, b), wd(s.un(mir.UnNot, T, a)), wd(s.un(mir.UnNeg, T, a)))
		} else {
			s.printf(fm("and %s or %s xor %s not %s\n"), bin(mir.BinBitAnd, a, b), bin(mir.BinBitOr, a, b), bin(mir.BinBitXor, a, b), wd(s.un(mir.UnNot, T, a)))
		}
		s.printf(fm("shl %s shr %s shl8 %s shr8 %s shl64 %s shr64 %s\n"), bin(mir.BinShl, a, sh), bin(mir.BinShr, a, sh), bin(mir.BinShl, a, sh8), bin(mir.BinShr, a, sh8), bin(mir.BinShl, a, sh64), bin(mir.BinShr, a, sh64))
		c := s.cast(mir.CastIntToInt, s.bin(mir.BinCmp, I8, a, b), I32)
		s.printf("cmp eq%d ne%d lt%d le%d gt%d ge%d c%d\n", cmp(mir.BinEq), cmp(mir.BinNe), cmp(mir.BinLt), cmp(mir.BinLe), cmp(mir.BinGt), cmp(mir.BinGe), c)
		tup := ty.NewTup(T, Bool)
		var ov []mir.Operand
		for _, op := range []mir.BinOp{mir.BinAddWithOverflow, mir.BinSubWithOverflow, mir.BinMulWithOverflow} {
			r := s.let(tup, binop(op, a, b))
			ov = append(ov, wd(cp(r, fld(0, T))), s.widen(cp(r, fld(1, Bool)), Bool))
		}
		s.printf(fmt.Sprintf("ovf add %s %%d sub %s %%d mul %s %%d\n", f, f, f), ov...)
		s.finishRet(ops)
	}
	main := w.cMain()
	{
		s := w.scBody(printf, I32)
		s.printf("== " + tag + "\n")
		mask := uint64(1)<<(8*intSize(T)) - 1
		if intSize(T) == 8 {
			mask = ^uint64(0)
		}
		for i, p := range scIntPairs {
			if uint64(p[1])&mask == 0 {
				continue
			}
			sh := scIntShifts[i]
			s.callFn(ops, ty.Types.Unit, ci(T, p[0]), ci(T, p[1]), ci(U32, sh[0]), ci(U8, sh[1]), ci(I64, sh[2]))
		}
		s.finishMain(main, 0)
	}
	w.expect(want, 0)
}

func TestScalarIntOpsI8(t *testing.T) {
	scIntOpsTest(t, "i8", `== i8
add 127 sub 73 mul -116 div 3 rem 19
and 0 or 127 xor 127 not -101 neg -100
shl 32 shr 12 shl8 100 shr8 100 shl64 0 shr64 0
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add 127 0 sub 73 0 mul -116 1
add -125 sub 125 mul -128 div -42 rem -2
and 0 or -125 xor -125 not 127 neg -128
shl 0 shr -64 shl8 0 shr8 -1 shl64 0 shr64 -64
cmp eq0 ne1 lt1 le1 gt0 ge0 c-1
ovf add -125 0 sub 125 1 mul -128 1
add -9 sub -5 mul 14 div 3 rem -1
and -8 or -1 xor 7 not 6 neg 7
shl -128 shr -1 shl8 -7 shr8 -7 shl64 -14 shr64 -4
cmp eq0 ne1 lt1 le1 gt0 ge0 c-1
ovf add -9 0 sub -5 0 mul 14 0
add -2 sub 0 mul 1 div 1 rem 0
and 127 or 127 xor 0 not -128 neg -127
shl -2 shr 63 shl8 -128 shr8 0 shl64 127 shr64 127
cmp eq1 ne0 lt0 le1 gt0 ge1 c0
ovf add -2 1 sub 0 0 mul 1 1
add -123 sub -123 mul -128 div 0 rem 5
and 0 or -123 xor -123 not -6 neg -5
shl 5 shr 5 shl8 10 shr8 2 shl64 -128 shr64 0
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add -123 0 sub -123 1 mul -128 1
add -31 sub -1 mul -16 div 1 rem -1
and -16 or -15 xor 1 not 15 neg 16
shl 0 shr -1 shl8 0 shr8 -1 shl64 -16 shr64 -16
cmp eq0 ne1 lt1 le1 gt0 ge0 c-1
ovf add -31 0 sub -1 0 mul -16 1
`)
}
func TestScalarIntOpsI16(t *testing.T) {
	scIntOpsTest(t, "i16", `== i16
add 127 sub 73 mul 2700 div 3 rem 19
and 0 or 127 xor 127 not -101 neg -100
shl 800 shr 12 shl8 25600 shr8 0 shl64 0 shr64 0
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add 127 0 sub 73 0 mul 2700 0
add -125 sub -131 mul -384 div -42 rem -2
and 0 or -125 xor -125 not 127 neg 128
shl 0 shr -1 shl8 -16384 shr8 -1 shl64 -256 shr64 -64
cmp eq0 ne1 lt1 le1 gt0 ge0 c-1
ovf add -125 0 sub -131 0 mul -384 0
add -9 sub -5 mul 14 div 3 rem -1
and -8 or -1 xor 7 not 6 neg 7
shl -32768 shr -1 shl8 -7 shr8 -7 shl64 -14 shr64 -4
cmp eq0 ne1 lt1 le1 gt0 ge0 c-1
ovf add -9 0 sub -5 0 mul 14 0
add 254 sub 0 mul 16129 div 1 rem 0
and 127 or 127 xor 0 not -128 neg -127
shl 254 shr 63 shl8 -32768 shr8 0 shl64 127 shr64 127
cmp eq1 ne0 lt0 le1 gt0 ge1 c0
ovf add 254 0 sub 0 0 mul 16129 0
add -123 sub 133 mul -640 div 0 rem 5
and 0 or -123 xor -123 not -6 neg -5
shl 5 shr 5 shl8 10 shr8 2 shl64 -32768 shr64 0
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add -123 0 sub 133 0 mul -640 0
add -8479 sub 8447 mul 4336 div 0 rem -16
and -8464 or -15 xor 8449 not 15 neg 16
shl -256 shr -1 shl8 0 shr8 -1 shl64 -4096 shr64 -1
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add -8479 0 sub 8447 0 mul 4336 1
`)
}
func TestScalarIntOpsI32(t *testing.T) {
	scIntOpsTest(t, "i32", `== i32
add 127 sub 73 mul 2700 div 3 rem 19
and 0 or 127 xor 127 not -101 neg -100
shl 800 shr 12 shl8 25600 shr8 0 shl64 0 shr64 0
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add 127 0 sub 73 0 mul 2700 0
add -125 sub -131 mul -384 div -42 rem -2
and 0 or -125 xor -125 not 127 neg 128
shl -65536 shr -1 shl8 -16384 shr8 -1 shl64 -256 shr64 -64
cmp eq0 ne1 lt1 le1 gt0 ge0 c-1
ovf add -125 0 sub -131 0 mul -384 0
add -9 sub -5 mul 14 div 3 rem -1
and -8 or -1 xor 7 not 6 neg 7
shl -2147483648 shr -1 shl8 -7 shr8 -7 shl64 -14 shr64 -4
cmp eq0 ne1 lt1 le1 gt0 ge0 c-1
ovf add -9 0 sub -5 0 mul 14 0
add 254 sub 0 mul 16129 div 1 rem 0
and 127 or 127 xor 0 not -128 neg -127
shl 254 shr 63 shl8 -2147483648 shr8 0 shl64 127 shr64 127
cmp eq1 ne0 lt0 le1 gt0 ge1 c0
ovf add 254 0 sub 0 0 mul 16129 0
add -123 sub 133 mul -640 div 0 rem 5
and 0 or -123 xor -123 not -6 neg -5
shl 5 shr 5 shl8 10 shr8 2 shl64 163840 shr64 0
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add -123 0 sub 133 0 mul -640 0
add -1698898207 sub 1698898175 mul 1412567280 div 0 rem -16
and -1698898192 or -15 xor 1698898177 not 15 neg 16
shl -256 shr -1 shl8 0 shr8 -1 shl64 -4096 shr64 -1
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add -1698898207 0 sub 1698898175 0 mul 1412567280 1
`)
}
func TestScalarIntOpsI64(t *testing.T) {
	scIntOpsTest(t, "i64", `== i64
add 127 sub 73 mul 2700 div 3 rem 19
and 0 or 127 xor 127 not -101 neg -100
shl 800 shr 12 shl8 25600 shr8 0 shl64 0 shr64 0
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add 127 0 sub 73 0 mul 2700 0
add -125 sub -131 mul -384 div -42 rem -2
and 0 or -125 xor -125 not 127 neg 128
shl -65536 shr -1 shl8 -16384 shr8 -1 shl64 -256 shr64 -64
cmp eq0 ne1 lt1 le1 gt0 ge0 c-1
ovf add -125 0 sub -131 0 mul -384 0
add -9 sub -5 mul 14 div 3 rem -1
and -8 or -1 xor 7 not 6 neg 7
shl -15032385536 shr -1 shl8 -7 shr8 -7 shl64 -14 shr64 -4
cmp eq0 ne1 lt1 le1 gt0 ge0 c-1
ovf add -9 0 sub -5 0 mul 14 0
add 254 sub 0 mul 16129 div 1 rem 0
and 127 or 127 xor 0 not -128 neg -127
shl 254 shr 63 shl8 -9223372036854775808 shr8 0 shl64 127 shr64 127
cmp eq1 ne0 lt0 le1 gt0 ge1 c0
ovf add 254 0 sub 0 0 mul 16129 0
add -123 sub 133 mul -640 div 0 rem 5
and 0 or -123 xor -123 not -6 neg -5
shl 5 shr 5 shl8 42949672960 shr8 0 shl64 163840 shr64 0
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add -123 0 sub 133 0 mul -640 0
add -7911603569390985503 sub 7911603569390985471 mul 6681820631143682288 div 7 rem 40992764608243545
and 1311768467463790320 or 9223372036854775793 xor 7911603569390985473 not -9223372036854775793 neg -9223372036854775792
shl -1099511627776 shr 134217727 shl8 0 shr8 0 shl64 -17592186044416 shr64 8388607
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add -7911603569390985503 1 sub 7911603569390985471 0 mul 6681820631143682288 1
`)
}
func TestScalarIntOpsIsize(t *testing.T) {
	scIntOpsTest(t, "isize", `== isize
add 127 sub 73 mul 2700 div 3 rem 19
and 0 or 127 xor 127 not -101 neg -100
shl 800 shr 12 shl8 25600 shr8 0 shl64 0 shr64 0
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add 127 0 sub 73 0 mul 2700 0
add -125 sub -131 mul -384 div -42 rem -2
and 0 or -125 xor -125 not 127 neg 128
shl -65536 shr -1 shl8 -16384 shr8 -1 shl64 -256 shr64 -64
cmp eq0 ne1 lt1 le1 gt0 ge0 c-1
ovf add -125 0 sub -131 0 mul -384 0
add -9 sub -5 mul 14 div 3 rem -1
and -8 or -1 xor 7 not 6 neg 7
shl -15032385536 shr -1 shl8 -7 shr8 -7 shl64 -14 shr64 -4
cmp eq0 ne1 lt1 le1 gt0 ge0 c-1
ovf add -9 0 sub -5 0 mul 14 0
add 254 sub 0 mul 16129 div 1 rem 0
and 127 or 127 xor 0 not -128 neg -127
shl 254 shr 63 shl8 -9223372036854775808 shr8 0 shl64 127 shr64 127
cmp eq1 ne0 lt0 le1 gt0 ge1 c0
ovf add 254 0 sub 0 0 mul 16129 0
add -123 sub 133 mul -640 div 0 rem 5
and 0 or -123 xor -123 not -6 neg -5
shl 5 shr 5 shl8 42949672960 shr8 0 shl64 163840 shr64 0
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add -123 0 sub 133 0 mul -640 0
add -7911603569390985503 sub 7911603569390985471 mul 6681820631143682288 div 7 rem 40992764608243545
and 1311768467463790320 or 9223372036854775793 xor 7911603569390985473 not -9223372036854775793 neg -9223372036854775792
shl -1099511627776 shr 134217727 shl8 0 shr8 0 shl64 -17592186044416 shr64 8388607
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add -7911603569390985503 1 sub 7911603569390985471 0 mul 6681820631143682288 1
`)
}
func TestScalarIntOpsU8(t *testing.T) {
	scIntOpsTest(t, "u8", `== u8
add 127 sub 73 mul 140 div 3 rem 19
and 0 or 127 xor 127 not 155
shl 32 shr 12 shl8 100 shr8 100 shl64 0 shr64 0
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add 127 0 sub 73 0 mul 140 1
add 131 sub 125 mul 128 div 42 rem 2
and 0 or 131 xor 131 not 127
shl 0 shr 64 shl8 0 shr8 1 shl64 0 shr64 64
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add 131 0 sub 125 0 mul 128 1
add 247 sub 251 mul 14 div 0 rem 249
and 248 or 255 xor 7 not 6
shl 128 shr 1 shl8 249 shr8 249 shl64 242 shr64 124
cmp eq0 ne1 lt1 le1 gt0 ge0 c-1
ovf add 247 1 sub 251 1 mul 14 1
add 254 sub 0 mul 1 div 1 rem 0
and 127 or 127 xor 0 not 128
shl 254 shr 63 shl8 128 shr8 0 shl64 127 shr64 127
cmp eq1 ne0 lt0 le1 gt0 ge1 c0
ovf add 254 0 sub 0 0 mul 1 1
add 133 sub 133 mul 128 div 0 rem 5
and 0 or 133 xor 133 not 250
shl 5 shr 5 shl8 10 shr8 2 shl64 128 shr64 0
cmp eq0 ne1 lt1 le1 gt0 ge0 c-1
ovf add 133 0 sub 133 1 mul 128 1
add 225 sub 255 mul 240 div 0 rem 240
and 240 or 241 xor 1 not 15
shl 0 shr 15 shl8 0 shr8 1 shl64 240 shr64 240
cmp eq0 ne1 lt1 le1 gt0 ge0 c-1
ovf add 225 1 sub 255 1 mul 240 1
`)
}
func TestScalarIntOpsU16(t *testing.T) {
	scIntOpsTest(t, "u16", `== u16
add 127 sub 73 mul 2700 div 3 rem 19
and 0 or 127 xor 127 not 65435
shl 800 shr 12 shl8 25600 shr8 0 shl64 0 shr64 0
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add 127 0 sub 73 0 mul 2700 0
add 65411 sub 65405 mul 65152 div 21802 rem 2
and 0 or 65411 xor 65411 not 127
shl 0 shr 127 shl8 49152 shr8 511 shl64 65280 shr64 32704
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add 65411 0 sub 65405 0 mul 65152 1
add 65527 sub 65531 mul 14 div 0 rem 65529
and 65528 or 65535 xor 7 not 6
shl 32768 shr 1 shl8 65529 shr8 65529 shl64 65522 shr64 32764
cmp eq0 ne1 lt1 le1 gt0 ge0 c-1
ovf add 65527 1 sub 65531 1 mul 14 1
add 254 sub 0 mul 16129 div 1 rem 0
and 127 or 127 xor 0 not 65408
shl 254 shr 63 shl8 32768 shr8 0 shl64 127 shr64 127
cmp eq1 ne0 lt0 le1 gt0 ge1 c0
ovf add 254 0 sub 0 0 mul 16129 0
add 65413 sub 133 mul 64896 div 0 rem 5
and 0 or 65413 xor 65413 not 65530
shl 5 shr 5 shl8 10 shr8 2 shl64 32768 shr64 0
cmp eq0 ne1 lt1 le1 gt0 ge0 c-1
ovf add 65413 0 sub 133 1 mul 64896 1
add 57057 sub 8447 mul 4336 div 1 rem 8447
and 57072 or 65521 xor 8449 not 15
shl 65280 shr 4095 shl8 0 shr8 1 shl64 61440 shr64 255
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add 57057 1 sub 8447 0 mul 4336 1
`)
}
func TestScalarIntOpsU32(t *testing.T) {
	scIntOpsTest(t, "u32", `== u32
add 127 sub 73 mul 2700 div 3 rem 19
and 0 or 127 xor 127 not 4294967195
shl 800 shr 12 shl8 25600 shr8 0 shl64 0 shr64 0
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add 127 0 sub 73 0 mul 2700 0
add 4294967171 sub 4294967165 mul 4294966912 div 1431655722 rem 2
and 0 or 4294967171 xor 4294967171 not 127
shl 4294901760 shr 8388607 shl8 4294950912 shr8 33554431 shl64 4294967040 shr64 2147483584
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add 4294967171 0 sub 4294967165 0 mul 4294966912 1
add 4294967287 sub 4294967291 mul 14 div 0 rem 4294967289
and 4294967288 or 4294967295 xor 7 not 6
shl 2147483648 shr 1 shl8 4294967289 shr8 4294967289 shl64 4294967282 shr64 2147483644
cmp eq0 ne1 lt1 le1 gt0 ge0 c-1
ovf add 4294967287 1 sub 4294967291 1 mul 14 1
add 254 sub 0 mul 16129 div 1 rem 0
and 127 or 127 xor 0 not 4294967168
shl 254 shr 63 shl8 2147483648 shr8 0 shl64 127 shr64 127
cmp eq1 ne0 lt0 le1 gt0 ge1 c0
ovf add 254 0 sub 0 0 mul 16129 0
add 4294967173 sub 133 mul 4294966656 div 0 rem 5
and 0 or 4294967173 xor 4294967173 not 4294967290
shl 5 shr 5 shl8 10 shr8 2 shl64 163840 shr64 0
cmp eq0 ne1 lt1 le1 gt0 ge0 c-1
ovf add 4294967173 0 sub 133 1 mul 4294966656 1
add 2596069089 sub 1698898175 mul 1412567280 div 1 rem 1698898175
and 2596069104 or 4294967281 xor 1698898177 not 15
shl 4294967040 shr 268435455 shl8 0 shr8 1 shl64 4294963200 shr64 16777215
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add 2596069089 1 sub 1698898175 0 mul 1412567280 1
`)
}
func TestScalarIntOpsU64(t *testing.T) {
	scIntOpsTest(t, "u64", `== u64
add 127 sub 73 mul 2700 div 3 rem 19
and 0 or 127 xor 127 not 18446744073709551515
shl 800 shr 12 shl8 25600 shr8 0 shl64 0 shr64 0
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add 127 0 sub 73 0 mul 2700 0
add 18446744073709551491 sub 18446744073709551485 mul 18446744073709551232 div 6148914691236517162 rem 2
and 0 or 18446744073709551491 xor 18446744073709551491 not 127
shl 18446744073709486080 shr 36028797018963967 shl8 18446744073709535232 shr8 144115188075855871 shl64 18446744073709551360 shr64 9223372036854775744
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add 18446744073709551491 0 sub 18446744073709551485 0 mul 18446744073709551232 1
add 18446744073709551607 sub 18446744073709551611 mul 14 div 0 rem 18446744073709551609
and 18446744073709551608 or 18446744073709551615 xor 7 not 6
shl 18446744058677166080 shr 8589934591 shl8 18446744073709551609 shr8 18446744073709551609 shl64 18446744073709551602 shr64 9223372036854775804
cmp eq0 ne1 lt1 le1 gt0 ge0 c-1
ovf add 18446744073709551607 1 sub 18446744073709551611 1 mul 14 1
add 254 sub 0 mul 16129 div 1 rem 0
and 127 or 127 xor 0 not 18446744073709551488
shl 254 shr 63 shl8 9223372036854775808 shr8 0 shl64 127 shr64 127
cmp eq1 ne0 lt0 le1 gt0 ge1 c0
ovf add 254 0 sub 0 0 mul 16129 0
add 18446744073709551493 sub 133 mul 18446744073709550976 div 0 rem 5
and 0 or 18446744073709551493 xor 18446744073709551493 not 18446744073709551610
shl 5 shr 5 shl8 42949672960 shr8 0 shl64 163840 shr64 0
cmp eq0 ne1 lt1 le1 gt0 ge0 c-1
ovf add 18446744073709551493 0 sub 133 1 mul 18446744073709550976 1
add 10535140504318566113 sub 7911603569390985471 mul 6681820631143682288 div 7 rem 40992764608243545
and 1311768467463790320 or 9223372036854775793 xor 7911603569390985473 not 9223372036854775823
shl 18446742974197923840 shr 134217727 shl8 0 shr8 0 shl64 18446726481523507200 shr64 8388607
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add 10535140504318566113 0 sub 7911603569390985471 0 mul 6681820631143682288 1
`)
}
func TestScalarIntOpsUsize(t *testing.T) {
	scIntOpsTest(t, "usize", `== usize
add 127 sub 73 mul 2700 div 3 rem 19
and 0 or 127 xor 127 not 18446744073709551515
shl 800 shr 12 shl8 25600 shr8 0 shl64 0 shr64 0
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add 127 0 sub 73 0 mul 2700 0
add 18446744073709551491 sub 18446744073709551485 mul 18446744073709551232 div 6148914691236517162 rem 2
and 0 or 18446744073709551491 xor 18446744073709551491 not 127
shl 18446744073709486080 shr 36028797018963967 shl8 18446744073709535232 shr8 144115188075855871 shl64 18446744073709551360 shr64 9223372036854775744
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add 18446744073709551491 0 sub 18446744073709551485 0 mul 18446744073709551232 1
add 18446744073709551607 sub 18446744073709551611 mul 14 div 0 rem 18446744073709551609
and 18446744073709551608 or 18446744073709551615 xor 7 not 6
shl 18446744058677166080 shr 8589934591 shl8 18446744073709551609 shr8 18446744073709551609 shl64 18446744073709551602 shr64 9223372036854775804
cmp eq0 ne1 lt1 le1 gt0 ge0 c-1
ovf add 18446744073709551607 1 sub 18446744073709551611 1 mul 14 1
add 254 sub 0 mul 16129 div 1 rem 0
and 127 or 127 xor 0 not 18446744073709551488
shl 254 shr 63 shl8 9223372036854775808 shr8 0 shl64 127 shr64 127
cmp eq1 ne0 lt0 le1 gt0 ge1 c0
ovf add 254 0 sub 0 0 mul 16129 0
add 18446744073709551493 sub 133 mul 18446744073709550976 div 0 rem 5
and 0 or 18446744073709551493 xor 18446744073709551493 not 18446744073709551610
shl 5 shr 5 shl8 42949672960 shr8 0 shl64 163840 shr64 0
cmp eq0 ne1 lt1 le1 gt0 ge0 c-1
ovf add 18446744073709551493 0 sub 133 1 mul 18446744073709550976 1
add 10535140504318566113 sub 7911603569390985471 mul 6681820631143682288 div 7 rem 40992764608243545
and 1311768467463790320 or 9223372036854775793 xor 7911603569390985473 not 9223372036854775823
shl 18446742974197923840 shr 134217727 shl8 0 shr8 0 shl64 18446726481523507200 shr64 8388607
cmp eq0 ne1 lt0 le0 gt1 ge1 c1
ovf add 10535140504318566113 0 sub 7911603569390985471 0 mul 6681820631143682288 1
`)
}

// ---------------------------------------------------------------------------
// Floats, chars and bools.
//
// Ground truth for the tests below: one Rust program (rustc --edition 2024,
// -O and debug agree), each section printed after a "== tag" line:
//
//	use std::hint::black_box as bb;
//	use std::mem::transmute;
//	unsafe extern "C" { fn printf(f: *const u8, ...) -> i32; }
//	macro_rules! p { ($f:literal $(, $a:expr)*) => { unsafe { printf(concat!($f, "\0").as_ptr() $(, $a)*); } }; }
//
// The functions of each section are quoted above the test using them;
// every function is #[inline(never)] and every argument goes through
// black_box.

var scFloatPairs = [][2]float64{
	{1.5, -0.25}, {1e300, 1e10}, {0.1, 0.2}, {math.Copysign(0, -1), 0}, {7.5, 2}, {-7.5, 2}, {math.NaN(), 1}, {1, math.NaN()},
	{math.Inf(1), math.Inf(-1)}, {math.Inf(1), math.Inf(1)}, {3, 0}, {-3, 0}, {1e-310, 3},
}

// scFloatOpsTest: (F = f64, P = "%.17g") or (F = f32, P = "%.9g"):
//
//	fn fops(a: F, b: F) {
//	    p!("add P sub P mul P div P rem P neg P\n", (a + b) as f64, (a - b) as f64, (a * b) as f64, (a / b) as f64, (a % b) as f64, (-a) as f64);
//	    p!("eq%d ne%d lt%d le%d gt%d ge%d\n", (a == b) as i32, (a != b) as i32, (a < b) as i32, (a <= b) as i32, (a > b) as i32, (a >= b) as i32);
//	}
//	const FPAIRS: [(f64, f64); 13] = [(1.5, -0.25), (1e300, 1e10), (0.1, 0.2), (-0.0, 0.0), (7.5, 2.0), (-7.5, 2.0), (f64::NAN, 1.0), (1.0, f64::NAN),
//	    (f64::INFINITY, f64::NEG_INFINITY), (f64::INFINITY, f64::INFINITY), (3.0, 0.0), (-3.0, 0.0), (1e-310, 3.0)];
//	main: p!("== f64\n"); for (a, b) in FPAIRS { f64ops(bb(a), bb(b)); }
//	      p!("== f32\n"); for (a, b) in FPAIRS { f32ops(bb(a as f32), bb(b as f32)); }
func scFloatOpsTest(t *testing.T, F *ty.Ty, want string) {
	w := newWorld(t)
	printf := w.printfDecl()
	F64, I32, Bool := ty.Types.F64, ty.Types.I32, ty.Types.Bool
	is32 := F == ty.Types.F32
	fops := w.fnDecl("fops", ty.AbiRust, ty.Types.Unit, F, F)
	{
		s := w.scBody(printf, ty.Types.Unit, F, F)
		a, b := cp(s.arg(0)), cp(s.arg(1))
		wd := func(o mir.Operand) mir.Operand {
			if is32 {
				return s.cast(mir.CastFloatToFloat, o, F64)
			}
			return o
		}
		bin := func(op mir.BinOp) mir.Operand { return wd(s.bin(op, F, a, b)) }
		cmp := func(op mir.BinOp) mir.Operand { return s.cast(mir.CastIntToInt, s.bin(op, Bool, a, b), I32) }
		f := "add %.17g sub %.17g mul %.17g div %.17g rem %.17g neg %.17g\n"
		if is32 {
			f = strings.ReplaceAll(f, "17", "9")
		}
		s.printf(f, bin(mir.BinAdd), bin(mir.BinSub), bin(mir.BinMul), bin(mir.BinDiv), bin(mir.BinRem), wd(s.un(mir.UnNeg, F, a)))
		s.printf("eq%d ne%d lt%d le%d gt%d ge%d\n", cmp(mir.BinEq), cmp(mir.BinNe), cmp(mir.BinLt), cmp(mir.BinLe), cmp(mir.BinGt), cmp(mir.BinGe))
		s.finishRet(fops)
	}
	main := w.cMain()
	{
		s := w.scBody(printf, I32)
		if is32 {
			s.printf("== f32\n")
		} else {
			s.printf("== f64\n")
		}
		for _, p := range scFloatPairs {
			if is32 {
				s.callFn(fops, ty.Types.Unit, cf32(float32(p[0])), cf32(float32(p[1])))
			} else {
				s.callFn(fops, ty.Types.Unit, cf64(p[0]), cf64(p[1]))
			}
		}
		s.finishMain(main, 0)
	}
	w.expect(want, 0)
}

func TestScalarFloatF64(t *testing.T) {
	scFloatOpsTest(t, ty.Types.F64, `== f64
add 1.25 sub 1.75 mul -0.375 div -6 rem 0 neg -1.5
eq0 ne1 lt0 le0 gt1 ge1
add 1.0000000000000001e+300 sub 1.0000000000000001e+300 mul inf div 1.0000000000000001e+290 rem 9400540160 neg -1.0000000000000001e+300
eq0 ne1 lt0 le0 gt1 ge1
add 0.30000000000000004 sub -0.10000000000000001 mul 0.020000000000000004 div 0.5 rem 0.10000000000000001 neg -0.10000000000000001
eq0 ne1 lt1 le1 gt0 ge0
add 0 sub -0 mul -0 div -nan rem -nan neg 0
eq1 ne0 lt0 le1 gt0 ge1
add 9.5 sub 5.5 mul 15 div 3.75 rem 1.5 neg -7.5
eq0 ne1 lt0 le0 gt1 ge1
add -5.5 sub -9.5 mul -15 div -3.75 rem -1.5 neg 7.5
eq0 ne1 lt1 le1 gt0 ge0
add nan sub nan mul nan div nan rem nan neg -nan
eq0 ne1 lt0 le0 gt0 ge0
add nan sub nan mul nan div nan rem nan neg -1
eq0 ne1 lt0 le0 gt0 ge0
add -nan sub inf mul -inf div -nan rem -nan neg -inf
eq0 ne1 lt0 le0 gt1 ge1
add inf sub -nan mul inf div -nan rem -nan neg -inf
eq1 ne0 lt0 le1 gt0 ge1
add 3 sub 3 mul 0 div inf rem -nan neg -3
eq0 ne1 lt0 le0 gt1 ge1
add -3 sub -3 mul -0 div -inf rem -nan neg 3
eq0 ne1 lt1 le1 gt0 ge0
add 3 sub -3 mul 2.9999999999999908e-310 div 3.3333333333331585e-311 rem 9.9999999999999694e-311 neg -9.9999999999999694e-311
eq0 ne1 lt1 le1 gt0 ge0
`)
}
func TestScalarFloatF32(t *testing.T) {
	scFloatOpsTest(t, ty.Types.F32, `== f32
add 1.25 sub 1.75 mul -0.375 div -6 rem 0 neg -1.5
eq0 ne1 lt0 le0 gt1 ge1
add inf sub inf mul inf div inf rem -nan neg -inf
eq0 ne1 lt0 le0 gt1 ge1
add 0.300000012 sub -0.100000001 mul 0.0200000014 div 0.5 rem 0.100000001 neg -0.100000001
eq0 ne1 lt1 le1 gt0 ge0
add 0 sub -0 mul -0 div -nan rem -nan neg 0
eq1 ne0 lt0 le1 gt0 ge1
add 9.5 sub 5.5 mul 15 div 3.75 rem 1.5 neg -7.5
eq0 ne1 lt0 le0 gt1 ge1
add -5.5 sub -9.5 mul -15 div -3.75 rem -1.5 neg 7.5
eq0 ne1 lt1 le1 gt0 ge0
add nan sub nan mul nan div nan rem nan neg -nan
eq0 ne1 lt0 le0 gt0 ge0
add nan sub nan mul nan div nan rem nan neg -1
eq0 ne1 lt0 le0 gt0 ge0
add -nan sub inf mul -inf div -nan rem -nan neg -inf
eq0 ne1 lt0 le0 gt1 ge1
add inf sub -nan mul inf div -nan rem -nan neg -inf
eq1 ne0 lt0 le1 gt0 ge1
add 3 sub 3 mul 0 div inf rem -nan neg -3
eq0 ne1 lt0 le0 gt1 ge1
add -3 sub -3 mul -0 div -inf rem -nan neg 3
eq0 ne1 lt1 le1 gt0 ge0
add 3 sub -3 mul 0 div 0 rem 0 neg -0
eq0 ne1 lt1 le1 gt0 ge0
`)
}

// TestScalarChar:
//
//	fn charops(c: char, d: char) {
//	    p!("%u %u eq%d ne%d lt%d le%d gt%d ge%d c%d\n", c as u32, d as u32, (c == d) as i32, (c != d) as i32, (c < d) as i32, (c <= d) as i32, (c > d) as i32, (c >= d) as i32, c.cmp(&d) as i8 as i32);
//	    p!("u8 %u back %u\n", (c as u8) as u32, ((c as u8) as char) as u32);
//	}
//	main: p!("== char\n"); for (c, d) in [('a', 'b'), ('\u{10FFFF}', 'z'), ('é', 'é'), ('\u{1F600}', '\0')] { charops(bb(c), bb(d)); }
func TestScalarChar(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	C, I32, U8, U32, I8, Bool := ty.Types.Char, ty.Types.I32, ty.Types.U8, ty.Types.U32, ty.Types.I8, ty.Types.Bool
	f := w.fnDecl("charops", ty.AbiRust, ty.Types.Unit, C, C)
	{
		s := w.scBody(printf, ty.Types.Unit, C, C)
		c, d := cp(s.arg(0)), cp(s.arg(1))
		cmp := func(op mir.BinOp) mir.Operand { return s.cast(mir.CastIntToInt, s.bin(op, Bool, c, d), I32) }
		s.printf("%u %u eq%d ne%d lt%d le%d gt%d ge%d c%d\n", s.cast(mir.CastIntToInt, c, U32), s.cast(mir.CastIntToInt, d, U32),
			cmp(mir.BinEq), cmp(mir.BinNe), cmp(mir.BinLt), cmp(mir.BinLe), cmp(mir.BinGt), cmp(mir.BinGe),
			s.cast(mir.CastIntToInt, s.bin(mir.BinCmp, I8, c, d), I32))
		b := s.cast(mir.CastIntToInt, c, U8)
		s.printf("u8 %u back %u\n", s.cast(mir.CastIntToInt, b, U32), s.cast(mir.CastIntToInt, s.cast(mir.CastIntToInt, b, C), U32))
		s.finishRet(f)
	}
	main := w.cMain()
	{
		s := w.scBody(printf, I32)
		s.printf("== char\n")
		for _, p := range [][2]rune{{'a', 'b'}, {0x10FFFF, 'z'}, {'é', 'é'}, {0x1F600, 0}} {
			s.callFn(f, ty.Types.Unit, cchar(p[0]), cchar(p[1]))
		}
		s.finishMain(main, 0)
	}
	w.expect(`== char
97 98 eq0 ne1 lt1 le1 gt0 ge0 c-1
u8 97 back 97
1114111 122 eq0 ne1 lt0 le0 gt1 ge1 c1
u8 255 back 255
233 233 eq1 ne0 lt0 le1 gt0 ge1 c0
u8 233 back 233
128512 0 eq0 ne1 lt0 le0 gt1 ge1 c1
u8 0 back 0
`, 0)
}

// TestScalarBool:
//
//	fn boolops(x: bool, y: bool) {
//	    p!("and%d or%d xor%d not%d eq%d ne%d lt%d le%d gt%d ge%d c%d\n", (x & y) as i32, (x | y) as i32, (x ^ y) as i32, (!x) as i32, (x == y) as i32, (x != y) as i32, (x < y) as i32, (x <= y) as i32, (x > y) as i32, (x >= y) as i32, x.cmp(&y) as i8 as i32);
//	    p!("i8 %d u64 %llu\n", (x as i8) as i32, x as u64);
//	}
//	main: p!("== bool\n"); for (x, y) in [(false, false), (false, true), (true, false), (true, true)] { boolops(bb(x), bb(y)); }
func TestScalarBool(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	I32, I8, Bool := ty.Types.I32, ty.Types.I8, ty.Types.Bool
	f := w.fnDecl("boolops", ty.AbiRust, ty.Types.Unit, Bool, Bool)
	{
		s := w.scBody(printf, ty.Types.Unit, Bool, Bool)
		x, y := cp(s.arg(0)), cp(s.arg(1))
		bi := func(o mir.Operand) mir.Operand { return s.cast(mir.CastIntToInt, o, I32) }
		op := func(op mir.BinOp) mir.Operand { return bi(s.bin(op, Bool, x, y)) }
		s.printf("and%d or%d xor%d not%d eq%d ne%d lt%d le%d gt%d ge%d c%d\n", op(mir.BinBitAnd), op(mir.BinBitOr), op(mir.BinBitXor), bi(s.un(mir.UnNot, Bool, x)),
			op(mir.BinEq), op(mir.BinNe), op(mir.BinLt), op(mir.BinLe), op(mir.BinGt), op(mir.BinGe), bi(s.bin(mir.BinCmp, I8, x, y)))
		s.printf("i8 %d u64 %llu\n", bi(s.cast(mir.CastIntToInt, x, I8)), s.cast(mir.CastIntToInt, x, ty.Types.U64))
		s.finishRet(f)
	}
	main := w.cMain()
	{
		s := w.scBody(printf, I32)
		s.printf("== bool\n")
		for _, p := range [][2]bool{{false, false}, {false, true}, {true, false}, {true, true}} {
			s.callFn(f, ty.Types.Unit, cbool(p[0]), cbool(p[1]))
		}
		s.finishMain(main, 0)
	}
	w.expect(`== bool
and0 or0 xor0 not1 eq1 ne0 lt0 le1 gt0 ge1 c0
i8 0 u64 0
and0 or1 xor1 not1 eq0 ne1 lt1 le1 gt0 ge0 c-1
i8 0 u64 0
and0 or1 xor1 not0 eq0 ne1 lt0 le0 gt1 ge1 c1
i8 1 u64 1
and1 or1 xor0 not0 eq1 ne0 lt0 le1 gt0 ge1 c0
i8 1 u64 1
`, 0)
}

// ---------------------------------------------------------------------------
// Casts.

// TestScalarCastIntToInt: every source width to every target width.
//
//	macro_rules! i2i { ($name:ident, $s:ty) => {
//	    fn $name(x: $s) {
//	        p!("%d %d %d %lld %lld %u %u %u %llu %llu\n", (x as i8) as i32, (x as i16) as i32, x as i32, x as i64, x as isize as i64, (x as u8) as u32, (x as u16) as u32, x as u32, x as u64, x as usize as u64);
//	    }
//	}; }
//	i2i!(c_i8, i8); ... for every integer type
//	const IVALS: [i64; 16] = [0, 1, -1, 127, 128, -129, 255, 256, 65535, -32769, 0x7fffffff, 0x80000000, -0x80000001, 0x1_0000_0001, i64::MIN, i64::MAX];
//	main: for each type S: p!("== i2i_S\n"); for v in IVALS { c_S(bb(v as S)); }
func TestScalarCastIntToInt(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	I32, I64, U32, U64 := ty.Types.I32, ty.Types.I64, ty.Types.U32, ty.Types.U64
	tags := []string{"i8", "i16", "i32", "i64", "isize", "u8", "u16", "u32", "u64", "usize"}
	fns := map[string]base.DefId{}
	for _, tag := range tags {
		S := scIntTypes[tag]
		f := w.fnDecl("c_"+tag, ty.AbiRust, ty.Types.Unit, S)
		s := w.scBody(printf, ty.Types.Unit, S)
		x := cp(s.arg(0))
		c := func(t *ty.Ty) mir.Operand { return s.cast(mir.CastIntToInt, x, t) }
		cc := func(t, t2 *ty.Ty) mir.Operand { return s.cast(mir.CastIntToInt, c(t), t2) }
		s.printf("%d %d %d %lld %lld %u %u %u %llu %llu\n", cc(ty.Types.I8, I32), cc(ty.Types.I16, I32), c(I32), c(I64), cc(ty.Types.Isize, I64),
			cc(ty.Types.U8, U32), cc(ty.Types.U16, U32), c(U32), c(U64), cc(ty.Types.Usize, U64))
		s.finishRet(f)
		fns[tag] = f
	}
	main := w.cMain()
	{
		s := w.scBody(printf, I32)
		for _, tag := range tags {
			s.printf("== i2i_" + tag + "\n")
			for _, v := range []int64{0, 1, -1, 127, 128, -129, 255, 256, 65535, -32769, 0x7fffffff, 0x80000000, -0x80000001, 0x1_0000_0001, math.MinInt64, math.MaxInt64} {
				s.callFn(fns[tag], ty.Types.Unit, ci(scIntTypes[tag], v))
			}
		}
		s.finishMain(main, 0)
	}
	w.expect(`== i2i_i8
0 0 0 0 0 0 0 0 0 0
1 1 1 1 1 1 1 1 1 1
-1 -1 -1 -1 -1 255 65535 4294967295 18446744073709551615 18446744073709551615
127 127 127 127 127 127 127 127 127 127
-128 -128 -128 -128 -128 128 65408 4294967168 18446744073709551488 18446744073709551488
127 127 127 127 127 127 127 127 127 127
-1 -1 -1 -1 -1 255 65535 4294967295 18446744073709551615 18446744073709551615
0 0 0 0 0 0 0 0 0 0
-1 -1 -1 -1 -1 255 65535 4294967295 18446744073709551615 18446744073709551615
-1 -1 -1 -1 -1 255 65535 4294967295 18446744073709551615 18446744073709551615
-1 -1 -1 -1 -1 255 65535 4294967295 18446744073709551615 18446744073709551615
0 0 0 0 0 0 0 0 0 0
-1 -1 -1 -1 -1 255 65535 4294967295 18446744073709551615 18446744073709551615
1 1 1 1 1 1 1 1 1 1
0 0 0 0 0 0 0 0 0 0
-1 -1 -1 -1 -1 255 65535 4294967295 18446744073709551615 18446744073709551615
`+`== i2i_i16
0 0 0 0 0 0 0 0 0 0
1 1 1 1 1 1 1 1 1 1
-1 -1 -1 -1 -1 255 65535 4294967295 18446744073709551615 18446744073709551615
127 127 127 127 127 127 127 127 127 127
-128 128 128 128 128 128 128 128 128 128
127 -129 -129 -129 -129 127 65407 4294967167 18446744073709551487 18446744073709551487
-1 255 255 255 255 255 255 255 255 255
0 256 256 256 256 0 256 256 256 256
-1 -1 -1 -1 -1 255 65535 4294967295 18446744073709551615 18446744073709551615
-1 32767 32767 32767 32767 255 32767 32767 32767 32767
-1 -1 -1 -1 -1 255 65535 4294967295 18446744073709551615 18446744073709551615
0 0 0 0 0 0 0 0 0 0
-1 -1 -1 -1 -1 255 65535 4294967295 18446744073709551615 18446744073709551615
1 1 1 1 1 1 1 1 1 1
0 0 0 0 0 0 0 0 0 0
-1 -1 -1 -1 -1 255 65535 4294967295 18446744073709551615 18446744073709551615
`+`== i2i_i32
0 0 0 0 0 0 0 0 0 0
1 1 1 1 1 1 1 1 1 1
-1 -1 -1 -1 -1 255 65535 4294967295 18446744073709551615 18446744073709551615
127 127 127 127 127 127 127 127 127 127
-128 128 128 128 128 128 128 128 128 128
127 -129 -129 -129 -129 127 65407 4294967167 18446744073709551487 18446744073709551487
-1 255 255 255 255 255 255 255 255 255
0 256 256 256 256 0 256 256 256 256
-1 -1 65535 65535 65535 255 65535 65535 65535 65535
-1 32767 -32769 -32769 -32769 255 32767 4294934527 18446744073709518847 18446744073709518847
-1 -1 2147483647 2147483647 2147483647 255 65535 2147483647 2147483647 2147483647
0 0 -2147483648 -2147483648 -2147483648 0 0 2147483648 18446744071562067968 18446744071562067968
-1 -1 2147483647 2147483647 2147483647 255 65535 2147483647 2147483647 2147483647
1 1 1 1 1 1 1 1 1 1
0 0 0 0 0 0 0 0 0 0
-1 -1 -1 -1 -1 255 65535 4294967295 18446744073709551615 18446744073709551615
`+`== i2i_i64
0 0 0 0 0 0 0 0 0 0
1 1 1 1 1 1 1 1 1 1
-1 -1 -1 -1 -1 255 65535 4294967295 18446744073709551615 18446744073709551615
127 127 127 127 127 127 127 127 127 127
-128 128 128 128 128 128 128 128 128 128
127 -129 -129 -129 -129 127 65407 4294967167 18446744073709551487 18446744073709551487
-1 255 255 255 255 255 255 255 255 255
0 256 256 256 256 0 256 256 256 256
-1 -1 65535 65535 65535 255 65535 65535 65535 65535
-1 32767 -32769 -32769 -32769 255 32767 4294934527 18446744073709518847 18446744073709518847
-1 -1 2147483647 2147483647 2147483647 255 65535 2147483647 2147483647 2147483647
0 0 -2147483648 2147483648 2147483648 0 0 2147483648 2147483648 2147483648
-1 -1 2147483647 -2147483649 -2147483649 255 65535 2147483647 18446744071562067967 18446744071562067967
1 1 1 4294967297 4294967297 1 1 1 4294967297 4294967297
0 0 0 -9223372036854775808 -9223372036854775808 0 0 0 9223372036854775808 9223372036854775808
-1 -1 -1 9223372036854775807 9223372036854775807 255 65535 4294967295 9223372036854775807 9223372036854775807
`+`== i2i_isize
0 0 0 0 0 0 0 0 0 0
1 1 1 1 1 1 1 1 1 1
-1 -1 -1 -1 -1 255 65535 4294967295 18446744073709551615 18446744073709551615
127 127 127 127 127 127 127 127 127 127
-128 128 128 128 128 128 128 128 128 128
127 -129 -129 -129 -129 127 65407 4294967167 18446744073709551487 18446744073709551487
-1 255 255 255 255 255 255 255 255 255
0 256 256 256 256 0 256 256 256 256
-1 -1 65535 65535 65535 255 65535 65535 65535 65535
-1 32767 -32769 -32769 -32769 255 32767 4294934527 18446744073709518847 18446744073709518847
-1 -1 2147483647 2147483647 2147483647 255 65535 2147483647 2147483647 2147483647
0 0 -2147483648 2147483648 2147483648 0 0 2147483648 2147483648 2147483648
-1 -1 2147483647 -2147483649 -2147483649 255 65535 2147483647 18446744071562067967 18446744071562067967
1 1 1 4294967297 4294967297 1 1 1 4294967297 4294967297
0 0 0 -9223372036854775808 -9223372036854775808 0 0 0 9223372036854775808 9223372036854775808
-1 -1 -1 9223372036854775807 9223372036854775807 255 65535 4294967295 9223372036854775807 9223372036854775807
`+
		`== i2i_u8
0 0 0 0 0 0 0 0 0 0
1 1 1 1 1 1 1 1 1 1
-1 255 255 255 255 255 255 255 255 255
127 127 127 127 127 127 127 127 127 127
-128 128 128 128 128 128 128 128 128 128
127 127 127 127 127 127 127 127 127 127
-1 255 255 255 255 255 255 255 255 255
0 0 0 0 0 0 0 0 0 0
-1 255 255 255 255 255 255 255 255 255
-1 255 255 255 255 255 255 255 255 255
-1 255 255 255 255 255 255 255 255 255
0 0 0 0 0 0 0 0 0 0
-1 255 255 255 255 255 255 255 255 255
1 1 1 1 1 1 1 1 1 1
0 0 0 0 0 0 0 0 0 0
-1 255 255 255 255 255 255 255 255 255
`+`== i2i_u16
0 0 0 0 0 0 0 0 0 0
1 1 1 1 1 1 1 1 1 1
-1 -1 65535 65535 65535 255 65535 65535 65535 65535
127 127 127 127 127 127 127 127 127 127
-128 128 128 128 128 128 128 128 128 128
127 -129 65407 65407 65407 127 65407 65407 65407 65407
-1 255 255 255 255 255 255 255 255 255
0 256 256 256 256 0 256 256 256 256
-1 -1 65535 65535 65535 255 65535 65535 65535 65535
-1 32767 32767 32767 32767 255 32767 32767 32767 32767
-1 -1 65535 65535 65535 255 65535 65535 65535 65535
0 0 0 0 0 0 0 0 0 0
-1 -1 65535 65535 65535 255 65535 65535 65535 65535
1 1 1 1 1 1 1 1 1 1
0 0 0 0 0 0 0 0 0 0
-1 -1 65535 65535 65535 255 65535 65535 65535 65535
`+`== i2i_u32
0 0 0 0 0 0 0 0 0 0
1 1 1 1 1 1 1 1 1 1
-1 -1 -1 4294967295 4294967295 255 65535 4294967295 4294967295 4294967295
127 127 127 127 127 127 127 127 127 127
-128 128 128 128 128 128 128 128 128 128
127 -129 -129 4294967167 4294967167 127 65407 4294967167 4294967167 4294967167
-1 255 255 255 255 255 255 255 255 255
0 256 256 256 256 0 256 256 256 256
-1 -1 65535 65535 65535 255 65535 65535 65535 65535
-1 32767 -32769 4294934527 4294934527 255 32767 4294934527 4294934527 4294934527
-1 -1 2147483647 2147483647 2147483647 255 65535 2147483647 2147483647 2147483647
0 0 -2147483648 2147483648 2147483648 0 0 2147483648 2147483648 2147483648
-1 -1 2147483647 2147483647 2147483647 255 65535 2147483647 2147483647 2147483647
1 1 1 1 1 1 1 1 1 1
0 0 0 0 0 0 0 0 0 0
-1 -1 -1 4294967295 4294967295 255 65535 4294967295 4294967295 4294967295
`+`== i2i_u64
0 0 0 0 0 0 0 0 0 0
1 1 1 1 1 1 1 1 1 1
-1 -1 -1 -1 -1 255 65535 4294967295 18446744073709551615 18446744073709551615
127 127 127 127 127 127 127 127 127 127
-128 128 128 128 128 128 128 128 128 128
127 -129 -129 -129 -129 127 65407 4294967167 18446744073709551487 18446744073709551487
-1 255 255 255 255 255 255 255 255 255
0 256 256 256 256 0 256 256 256 256
-1 -1 65535 65535 65535 255 65535 65535 65535 65535
-1 32767 -32769 -32769 -32769 255 32767 4294934527 18446744073709518847 18446744073709518847
-1 -1 2147483647 2147483647 2147483647 255 65535 2147483647 2147483647 2147483647
0 0 -2147483648 2147483648 2147483648 0 0 2147483648 2147483648 2147483648
-1 -1 2147483647 -2147483649 -2147483649 255 65535 2147483647 18446744071562067967 18446744071562067967
1 1 1 4294967297 4294967297 1 1 1 4294967297 4294967297
0 0 0 -9223372036854775808 -9223372036854775808 0 0 0 9223372036854775808 9223372036854775808
-1 -1 -1 9223372036854775807 9223372036854775807 255 65535 4294967295 9223372036854775807 9223372036854775807
`+`== i2i_usize
0 0 0 0 0 0 0 0 0 0
1 1 1 1 1 1 1 1 1 1
-1 -1 -1 -1 -1 255 65535 4294967295 18446744073709551615 18446744073709551615
127 127 127 127 127 127 127 127 127 127
-128 128 128 128 128 128 128 128 128 128
127 -129 -129 -129 -129 127 65407 4294967167 18446744073709551487 18446744073709551487
-1 255 255 255 255 255 255 255 255 255
0 256 256 256 256 0 256 256 256 256
-1 -1 65535 65535 65535 255 65535 65535 65535 65535
-1 32767 -32769 -32769 -32769 255 32767 4294934527 18446744073709518847 18446744073709518847
-1 -1 2147483647 2147483647 2147483647 255 65535 2147483647 2147483647 2147483647
0 0 -2147483648 2147483648 2147483648 0 0 2147483648 2147483648 2147483648
-1 -1 2147483647 -2147483649 -2147483649 255 65535 2147483647 18446744071562067967 18446744071562067967
1 1 1 4294967297 4294967297 1 1 1 4294967297 4294967297
0 0 0 -9223372036854775808 -9223372036854775808 0 0 0 9223372036854775808 9223372036854775808
-1 -1 -1 9223372036854775807 9223372036854775807 255 65535 4294967295 9223372036854775807 9223372036854775807
`, 0)
}

// TestScalarCastFloatToInt: saturating float->int casts, NaN -> 0.
//
//	fn f2i(x: f64) { p!("%d %d %d %lld %u %u %u %llu\n", (x as i8) as i32, (x as i16) as i32, x as i32, x as i64, (x as u8) as u32, (x as u16) as u32, x as u32, x as u64); }
//	fn f2i32(x: f32) { same body }
//	const FVALS: [f64; 22] = [0.0, -0.9, 1.9, 127.5, 128.0, -129.0, 255.9, 256.0, 65535.5, -1.0, 2147483647.5, 2147483648.0, -2147483649.0, 4294967296.0,
//	    9.3e18, 1.9e19, -9.3e18, 1e30, -1e30, f64::INFINITY, f64::NEG_INFINITY, f64::NAN];
//	main: p!("== f2i\n"); for v in FVALS { f2i(bb(v)); } for v in FVALS { f2i32(bb(v as f32)); }
func TestScalarCastFloatToInt(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	I8, I16, I32, I64, U8, U16, U32, U64 := ty.Types.I8, ty.Types.I16, ty.Types.I32, ty.Types.I64, ty.Types.U8, ty.Types.U16, ty.Types.U32, ty.Types.U64
	mk := func(name string, F *ty.Ty) base.DefId {
		f := w.fnDecl(name, ty.AbiRust, ty.Types.Unit, F)
		s := w.scBody(printf, ty.Types.Unit, F)
		x := cp(s.arg(0))
		c := func(t *ty.Ty) mir.Operand { return s.cast(mir.CastFloatToInt, x, t) }
		cc := func(t, t2 *ty.Ty) mir.Operand { return s.cast(mir.CastIntToInt, c(t), t2) }
		s.printf("%d %d %d %lld %u %u %u %llu\n", cc(I8, I32), cc(I16, I32), c(I32), c(I64), cc(U8, U32), cc(U16, U32), c(U32), c(U64))
		s.finishRet(f)
		return f
	}
	f64f, f32f := mk("f2i", ty.Types.F64), mk("f2i32", ty.Types.F32)
	vals := []float64{0, -0.9, 1.9, 127.5, 128, -129, 255.9, 256, 65535.5, -1, 2147483647.5, 2147483648, -2147483649, 4294967296,
		9.3e18, 1.9e19, -9.3e18, 1e30, -1e30, math.Inf(1), math.Inf(-1), math.NaN()}
	main := w.cMain()
	{
		s := w.scBody(printf, I32)
		s.printf("== f2i\n")
		for _, v := range vals {
			s.callFn(f64f, ty.Types.Unit, cf64(v))
		}
		for _, v := range vals {
			s.callFn(f32f, ty.Types.Unit, cf32(float32(v)))
		}
		s.finishMain(main, 0)
	}
	w.expect(`== f2i
0 0 0 0 0 0 0 0
0 0 0 0 0 0 0 0
1 1 1 1 1 1 1 1
127 127 127 127 127 127 127 127
127 128 128 128 128 128 128 128
-128 -129 -129 -129 0 0 0 0
127 255 255 255 255 255 255 255
127 256 256 256 255 256 256 256
127 32767 65535 65535 255 65535 65535 65535
-1 -1 -1 -1 0 0 0 0
127 32767 2147483647 2147483647 255 65535 2147483647 2147483647
127 32767 2147483647 2147483648 255 65535 2147483648 2147483648
-128 -32768 -2147483648 -2147483649 0 0 0 0
127 32767 2147483647 4294967296 255 65535 4294967295 4294967296
127 32767 2147483647 9223372036854775807 255 65535 4294967295 9300000000000000000
127 32767 2147483647 9223372036854775807 255 65535 4294967295 18446744073709551615
-128 -32768 -2147483648 -9223372036854775808 0 0 0 0
127 32767 2147483647 9223372036854775807 255 65535 4294967295 18446744073709551615
-128 -32768 -2147483648 -9223372036854775808 0 0 0 0
127 32767 2147483647 9223372036854775807 255 65535 4294967295 18446744073709551615
-128 -32768 -2147483648 -9223372036854775808 0 0 0 0
0 0 0 0 0 0 0 0
0 0 0 0 0 0 0 0
0 0 0 0 0 0 0 0
1 1 1 1 1 1 1 1
127 127 127 127 127 127 127 127
127 128 128 128 128 128 128 128
-128 -129 -129 -129 0 0 0 0
127 255 255 255 255 255 255 255
127 256 256 256 255 256 256 256
127 32767 65535 65535 255 65535 65535 65535
-1 -1 -1 -1 0 0 0 0
127 32767 2147483647 2147483648 255 65535 2147483648 2147483648
127 32767 2147483647 2147483648 255 65535 2147483648 2147483648
-128 -32768 -2147483648 -2147483648 0 0 0 0
127 32767 2147483647 4294967296 255 65535 4294967295 4294967296
127 32767 2147483647 9223372036854775807 255 65535 4294967295 9300000300729368576
127 32767 2147483647 9223372036854775807 255 65535 4294967295 18446744073709551615
-128 -32768 -2147483648 -9223372036854775808 0 0 0 0
127 32767 2147483647 9223372036854775807 255 65535 4294967295 18446744073709551615
-128 -32768 -2147483648 -9223372036854775808 0 0 0 0
127 32767 2147483647 9223372036854775807 255 65535 4294967295 18446744073709551615
-128 -32768 -2147483648 -9223372036854775808 0 0 0 0
0 0 0 0 0 0 0 0
`, 0)
}

// TestScalarCastIntToFloat: signed/unsigned int->float incl. u64 values
// with the top bit set and rounding.
//
//	fn i2f(x: i64, u: u64) {
//	    p!("%.17g %.17g %.9g %.9g\n", x as f64, u as f64, (x as f32) as f64, (u as f32) as f64);
//	    let (b, c, d, e) = (x as i8, u as u8, x as i32, u as u32);
//	    p!("%.17g %.17g %.17g %.17g %.9g %.9g\n", b as f64, c as f64, d as f64, e as f64, (d as f32) as f64, (e as f32) as f64);
//	}
//	const I2F: [(i64, u64); 7] = [(0, 0), (-1, u64::MAX), (i64::MIN, 0x8000000000000001), (9007199254740993, 9007199254740993),
//	    (i64::MAX, 0x8000000000000000), (-123456789, 18446744073709550592), (16777217, 16777217)];
//	main: p!("== i2f\n"); for (x, u) in I2F { i2f(bb(x), bb(u)); }
func TestScalarCastIntToFloat(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	I8, I32, I64, U8, U32, U64, F32, F64 := ty.Types.I8, ty.Types.I32, ty.Types.I64, ty.Types.U8, ty.Types.U32, ty.Types.U64, ty.Types.F32, ty.Types.F64
	f := w.fnDecl("i2f", ty.AbiRust, ty.Types.Unit, I64, U64)
	{
		s := w.scBody(printf, ty.Types.Unit, I64, U64)
		x, u := cp(s.arg(0)), cp(s.arg(1))
		tf := func(o mir.Operand) mir.Operand { return s.cast(mir.CastIntToFloat, o, F64) }
		tf32 := func(o mir.Operand) mir.Operand {
			return s.cast(mir.CastFloatToFloat, s.cast(mir.CastIntToFloat, o, F32), F64)
		}
		s.printf("%.17g %.17g %.9g %.9g\n", tf(x), tf(u), tf32(x), tf32(u))
		b, c, d, e := s.cast(mir.CastIntToInt, x, I8), s.cast(mir.CastIntToInt, u, U8), s.cast(mir.CastIntToInt, x, I32), s.cast(mir.CastIntToInt, u, U32)
		s.printf("%.17g %.17g %.17g %.17g %.9g %.9g\n", tf(b), tf(c), tf(d), tf(e), tf32(d), tf32(e))
		s.finishRet(f)
	}
	main := w.cMain()
	{
		s := w.scBody(printf, I32)
		s.printf("== i2f\n")
		for _, p := range [][2]uint64{{0, 0}, {^uint64(0), ^uint64(0)}, {1 << 63, 0x8000000000000001}, {9007199254740993, 9007199254740993},
			{math.MaxInt64, 0x8000000000000000}, {uint64(0xFFFFFFFFF8A432EB), 18446744073709550592}, {16777217, 16777217}} {
			s.callFn(f, ty.Types.Unit, ci(I64, int64(p[0])), ci(U64, int64(p[1])))
		}
		s.finishMain(main, 0)
	}
	w.expect(`== i2f
0 0 0 0
0 0 0 0 0 0
-1 1.8446744073709552e+19 -1 1.84467441e+19
-1 255 -1 4294967295 -1 4.2949673e+09
-9.2233720368547758e+18 9.2233720368547758e+18 -9.22337204e+18 9.22337204e+18
0 1 0 1 0 1
9007199254740992 9007199254740992 9.00719925e+15 9.00719925e+15
1 1 1 1 1 1
9.2233720368547758e+18 9.2233720368547758e+18 9.22337204e+18 9.22337204e+18
-1 0 -1 0 -1 0
-123456789 1.8446744073709552e+19 -123456792 1.84467441e+19
-21 0 -123456789 4294966272 -123456792 4.29496627e+09
16777217 16777217 16777216 16777216
1 1 16777217 16777217 16777216 16777216
`, 0)
}

// TestScalarCastFloatToFloat:
//
//	fn f2f(x: f64, y: f32) { let a = x as f32; p!("%.9g %.17g %d\n", a as f64, y as f64, (a != a) as i32); }
//	const F2F: [(f64, f32); 7] = [(0.1, 0.1), (1e40, 3.4e38), (1e-50, 1e-45), (-0.0, -0.0), (f64::NAN, f32::NAN), (16777217.0, 16777217.0), (2.5e-39, 2.5e-39)];
//	main: p!("== f2f\n"); for (x, y) in F2F { f2f(bb(x), bb(y)); }
func TestScalarCastFloatToFloat(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	F32, F64 := ty.Types.F32, ty.Types.F64
	f := w.fnDecl("f2f", ty.AbiRust, ty.Types.Unit, F64, F32)
	{
		s := w.scBody(printf, ty.Types.Unit, F64, F32)
		a := s.cast(mir.CastFloatToFloat, cp(s.arg(0)), F32)
		s.printf("%.9g %.17g %d\n", s.cast(mir.CastFloatToFloat, a, F64), s.cast(mir.CastFloatToFloat, cp(s.arg(1)), F64),
			s.cast(mir.CastIntToInt, s.bin(mir.BinNe, ty.Types.Bool, a, a), ty.Types.I32))
		s.finishRet(f)
	}
	main := w.cMain()
	{
		s := w.scBody(printf, ty.Types.I32)
		s.printf("== f2f\n")
		for _, p := range [][2]float64{{0.1, 0.1}, {1e40, 3.4e38}, {1e-50, 1e-45}, {math.Copysign(0, -1), math.Copysign(0, -1)}, {math.NaN(), math.NaN()}, {16777217, 16777217}, {2.5e-39, 2.5e-39}} {
			s.callFn(f, ty.Types.Unit, cf64(p[0]), cf32(float32(p[1])))
		}
		s.finishMain(main, 0)
	}
	w.expect(`== f2f
0.100000001 0.10000000149011612 0
inf 3.3999999521443642e+38 0
0 1.4012984643248171e-45 0
-0 -0 0
nan nan 1
16777216 16777216 0
2.50000054e-39 2.5000005382633331e-39 0
`, 0)
}

// TestScalarCastTransmute: int<->float and between same-size structs and
// arrays.
//
//	#[repr(C)] #[derive(Clone, Copy)] struct P2 { a: u32, b: u32 }
//	fn tm(x: f64, y: f32, z: u64, w: u32) { unsafe {
//	    p!("%016llx %08x %.17g %.9g\n", transmute::<f64, u64>(x), transmute::<f32, u32>(y), transmute::<u64, f64>(z), transmute::<u32, f32>(w) as f64);
//	    let s: P2 = transmute(z);
//	    p!("%x %x\n", s.a, s.b);
//	    let h: [u16; 4] = transmute(s);
//	    p!("%x %x %x %x\n", h[0] as u32, h[1] as u32, h[2] as u32, h[3] as u32);
//	    let back: u64 = transmute(h);
//	    p!("%llx\n", back);
//	    let b4: [u8; 4] = transmute(w);
//	    p!("%x %x %x %x\n", b4[0] as u32, b4[1] as u32, b4[2] as u32, b4[3] as u32);
//	    let i: i32 = transmute(y);
//	    p!("%d\n", i);
//	}}
//	main: p!("== transmute\n");
//	    tm(bb(-1.5), bb(0.1), bb(0x4009_21fb_5444_2d18), bb(0x3fc0_0000));
//	    tm(bb(f64::INFINITY), bb(-0.0), bb(0x0123_4567_89ab_cdef), bb(0xdead_beef));
func TestScalarCastTransmute(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	F32, F64, U16, U32, U64, U8, I32 := ty.Types.F32, ty.Types.F64, ty.Types.U16, ty.Types.U32, ty.Types.U64, ty.Types.U8, ty.Types.I32
	p2 := w.structTy("P2", ty.ReprOptions{Flags: ty.ReprC}, U32, U32)
	h4 := ty.NewArrayUsize(U16, 4)
	b4 := ty.NewArrayUsize(U8, 4)
	f := w.fnDecl("tm", ty.AbiRust, ty.Types.Unit, F64, F32, U64, U32)
	{
		s := w.scBody(printf, ty.Types.Unit, F64, F32, U64, U32)
		x, y, z, wv := cp(s.arg(0)), cp(s.arg(1)), cp(s.arg(2)), cp(s.arg(3))
		tm := func(o mir.Operand, t *ty.Ty) mir.Operand { return s.cast(mir.CastTransmute, o, t) }
		s.printf("%016llx %08x %.17g %.9g\n", tm(x, U64), tm(y, U32), tm(z, F64), s.cast(mir.CastFloatToFloat, tm(wv, F32), F64))
		sv := s.let(p2, &mir.Cast{Kind: mir.SimpleCast(mir.CastTransmute), Operand: z, Ty: p2})
		s.printf("%x %x\n", cp(sv, fld(0, U32)), cp(sv, fld(1, U32)))
		h := s.let(h4, &mir.Cast{Kind: mir.SimpleCast(mir.CastTransmute), Operand: cp(sv), Ty: h4})
		e := func(l mir.Local, i uint64, n uint64) mir.Operand {
			return s.cast(mir.CastIntToInt, cp(l, mir.ConstantIndexElem(i, n, false)), U32)
		}
		s.printf("%x %x %x %x\n", e(h, 0, 4), e(h, 1, 4), e(h, 2, 4), e(h, 3, 4))
		s.printf("%llx\n", tm(cp(h), U64))
		bv := s.let(b4, &mir.Cast{Kind: mir.SimpleCast(mir.CastTransmute), Operand: wv, Ty: b4})
		s.printf("%x %x %x %x\n", e(bv, 0, 4), e(bv, 1, 4), e(bv, 2, 4), e(bv, 3, 4))
		s.printf("%d\n", tm(y, I32))
		s.finishRet(f)
	}
	main := w.cMain()
	{
		s := w.scBody(printf, I32)
		s.printf("== transmute\n")
		s.callFn(f, ty.Types.Unit, cf64(-1.5), cf32(0.1), ci(U64, 0x4009_21fb_5444_2d18), ci(U32, 0x3fc0_0000))
		s.callFn(f, ty.Types.Unit, cf64(math.Inf(1)), cf32(float32(math.Copysign(0, -1))), ci(U64, 0x0123_4567_89ab_cdef), ci(U32, 0xdead_beef))
		s.finishMain(main, 0)
	}
	w.expect(`== transmute
bff8000000000000 3dcccccd 3.1415926535897931 1.5
54442d18 400921fb
2d18 5444 21fb 4009
400921fb54442d18
0 0 c0 3f
1036831949
7ff0000000000000 80000000 3.5127005640885037e-303 -6.2598534e+18
89abcdef 1234567
cdef 89ab 4567 123
123456789abcdef
ef be ad de
-2147483648
`, 0)
}

// TestScalarCastPointers: PtrToPtr (thin and fat->thin), MutToConstPointer,
// ArrayToPointer, PointerExposeProvenance/WithExposedProvenance, Unsize +
// PtrMetadata, ReifyFnPointer (safe and unsafe fn items), UnsafeFnPointer,
// FnPtrToPtr and Transmute back to a fn pointer, with calls through every
// fn pointer.
//
//	fn add1(x: i32) -> i32 { x + 1 }
//	unsafe fn sub1(x: i32) -> i32 { x - 1 }
//	fn ptrs(k: i32) { unsafe {
//	    let mut arr = [10i32, 20, 30];
//	    let pa: *mut [i32; 3] = &raw mut arr;
//	    let p = pa as *mut i32;
//	    let pc: *const i32 = p;
//	    let ap: *const i32 = &arr as *const i32;
//	    let addr = pc as usize;
//	    let back = addr as *const i32;
//	    let sl: *const [i32] = &raw const arr;
//	    let thin = sl as *const i32;
//	    let len = sl.len();
//	    p!("%d %d %d %d\n", *back, *ap.add(1), *thin.add(2), len as i32);
//	    *p = k;
//	    p!("%d\n", arr[0]);
//	    let f: fn(i32) -> i32 = add1;
//	    let uf: unsafe fn(i32) -> i32 = f;
//	    let sf: unsafe fn(i32) -> i32 = sub1;
//	    let fp = f as *const ();
//	    let f2: fn(i32) -> i32 = transmute(fp);
//	    p!("%d %d %d %d\n", f(k), uf(k), sf(k), f2(k));
//	    p!("%d %d %d\n", (back == pc) as i32, (thin == pc) as i32, (fp as usize == f as usize) as i32);
//	}}
//	main: p!("== ptrcast\n"); ptrs(bb(77));
func TestScalarCastPointers(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	I32, Usize, Bool := ty.Types.I32, ty.Types.Usize, ty.Types.Bool
	add1 := w.fnDecl("add1", ty.AbiRust, I32, I32)
	{
		s := w.scBody(printf, I32, I32)
		s.assign(s.cur(), pl(0), binop(mir.BinAdd, cp(s.arg(0)), ci(I32, 1)))
		s.finishRet(add1)
	}
	sub1 := w.fnDecl("sub1", ty.AbiRust, I32, I32)
	w.mu.Lock()
	w.sigs[sub1] = ty.NewFnSig([]*ty.Ty{I32}, I32, false, ty.Unsafe, ty.AbiRust)
	w.mu.Unlock()
	{
		s := w.scBody(printf, I32, I32)
		s.assign(s.cur(), pl(0), binop(mir.BinSub, cp(s.arg(0)), ci(I32, 1)))
		s.finishRet(sub1)
	}
	scSizedLang(w)
	arrT := ty.NewArrayUsize(I32, 3)
	fnT := ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{I32}, I32, false, ty.Safe, ty.AbiRust))
	ufnT := ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{I32}, I32, false, ty.Unsafe, ty.AbiRust))
	voidP := ty.NewImmPtr(ty.Types.Unit)
	ptrs := w.fnDecl("ptrs", ty.AbiRust, ty.Types.Unit, I32)
	{
		s := w.scBody(printf, ty.Types.Unit, I32)
		k := cp(s.arg(0))
		arr := s.let(arrT, &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggArray, Ty: I32}, Operands: []mir.Operand{ci(I32, 10), ci(I32, 20), ci(I32, 30)}})
		pa := s.let(ty.NewMutPtr(arrT), &mir.RawPtr{Kind: mir.RawPtrMut, Place: pl(arr)})
		p := s.cast(mir.CastPtrToPtr, cp(pa), ty.NewMutPtr(I32))
		pc := s.coerce(ty.MutToConstPointer, p, ty.NewImmPtr(I32))
		ca := s.let(ty.NewImmPtr(arrT), &mir.RawPtr{Kind: mir.RawPtrConst, Place: pl(arr)})
		ap := s.coerce(ty.ArrayToPointer, cp(ca), ty.NewImmPtr(I32))
		addr := s.cast(mir.CastPointerExposeProvenance, pc, Usize)
		back := s.cast(mir.CastPointerWithExposedProvenance, addr, ty.NewImmPtr(I32))
		sl := s.coerce(ty.Unsize, cp(ca), ty.NewImmPtr(ty.NewSlice(I32)))
		thin := s.cast(mir.CastPtrToPtr, sl, ty.NewImmPtr(I32))
		ln := s.un(mir.UnPtrMetadata, Usize, sl)
		derefOf := func(o mir.Operand) mir.Operand {
			l := s.let(ty.NewImmPtr(I32), use_(o))
			return cp(l, deref)
		}
		ap1 := s.bin(mir.BinOffset, ty.NewImmPtr(I32), ap, ci(Usize, 1))
		th2 := s.bin(mir.BinOffset, ty.NewImmPtr(I32), thin, ci(Usize, 2))
		s.printf("%d %d %d %d\n", derefOf(back), derefOf(ap1), derefOf(th2), s.cast(mir.CastIntToInt, ln, I32))
		pm := s.let(ty.NewMutPtr(I32), use_(p))
		s.assign(s.cur(), pl(pm, deref), use_(k))
		s.printf("%d\n", cp(arr, mir.ConstantIndexElem(0, 3, false)))
		f := &mir.Cast{Kind: mir.PointerCoercionCast(ty.PointerCoercion{Kind: ty.ReifyFnPointer, Safety: ty.Safe}, mir.CoercionImplicit), Operand: w.fnOp(add1), Ty: fnT}
		fl := s.let(fnT, f)
		uf := s.coerce(ty.UnsafeFnPointer, cp(fl), ufnT)
		sf := s.let(ufnT, &mir.Cast{Kind: mir.PointerCoercionCast(ty.PointerCoercion{Kind: ty.ReifyFnPointer, Safety: ty.Unsafe}, mir.CoercionImplicit), Operand: w.fnOp(sub1), Ty: ufnT})
		fp := s.cast(mir.CastFnPtrToPtr, cp(fl), voidP)
		f2 := s.cast(mir.CastTransmute, fp, fnT)
		r1 := s.callOp(cp(fl), I32, k)
		r2 := s.callOp(uf, I32, k)
		r3 := s.callOp(cp(sf), I32, k)
		r4 := s.callOp(f2, I32, k)
		s.printf("%d %d %d %d\n", r1, r2, r3, r4)
		eq := func(a, b mir.Operand) mir.Operand { return s.cast(mir.CastIntToInt, s.bin(mir.BinEq, Bool, a, b), I32) }
		s.printf("%d %d %d\n", eq(back, pc), eq(thin, pc),
			eq(s.cast(mir.CastPointerExposeProvenance, fp, Usize), s.cast(mir.CastPointerExposeProvenance, cp(fl), Usize)))
		s.finishRet(ptrs)
	}
	main := w.cMain()
	{
		s := w.scBody(printf, I32)
		s.printf("== ptrcast\n")
		s.callFn(ptrs, ty.Types.Unit, ci(I32, 77))
		s.finishMain(main, 0)
	}
	w.expect(`== ptrcast
10 20 30 3
77
78 78 76 78
1 1 1
`, 0)
}

// ---------------------------------------------------------------------------
// Control flow.

// TestScalarLoops:
//
//	fn sum(n: u64) -> u64 { let mut s: u64 = 0; let mut i = 0; while i < n { i += 1; s = s.wrapping_add(i * i); } s }
//	fn collatz(mut n: u64) -> u32 { let mut steps = 0; while n != 1 { if n % 2 == 0 { n /= 2 } else { n = 3 * n + 1 } steps += 1; } steps }
//	main: p!("== loops\n");
//	    p!("sum %llu %llu %llu\n", sum(bb(0)), sum(bb(10)), sum(bb(3_000_000)));
//	    p!("collatz %u %u\n", collatz(bb(27)), collatz(bb(837799)));
func TestScalarLoops(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	U64, U32, Bool := ty.Types.U64, ty.Types.U32, ty.Types.Bool
	sum := w.fnDecl("sum", ty.AbiRust, U64, U64)
	{
		b := w.body(U64, U64)
		bb0, head, body, exit := b.bb(), b.bb(), b.bb(), b.bb()
		s, i, c, sq := b.tmp(U64), b.tmp(U64), b.tmp(Bool), b.tmp(U64)
		b.assign(bb0, pl(s), use_(ci(U64, 0)))
		b.assign(bb0, pl(i), use_(ci(U64, 0)))
		b.gotoBB(bb0, head)
		b.assign(head, pl(c), binop(mir.BinLt, cp(i), cp(b.arg(0))))
		b.term(head, &mir.SwitchInt{Discr: mv(c), Targets: mir.NewSwitchTargets(u128s(0), []mir.BasicBlock{exit}, body)})
		b.assign(body, pl(i), binop(mir.BinAdd, cp(i), ci(U64, 1)))
		b.assign(body, pl(sq), binop(mir.BinMul, cp(i), cp(i)))
		b.assign(body, pl(s), binop(mir.BinAdd, cp(s), cp(sq)))
		b.gotoBB(body, head)
		b.assign(exit, pl(0), use_(cp(s)))
		b.ret(exit)
		w.define(sum, b.finish(sum))
	}
	collatz := w.fnDecl("collatz", ty.AbiRust, U32, U64)
	{
		b := w.body(U32, U64)
		n := b.arg(0)
		bb0, head, test, even, odd, inc, exit := b.bb(), b.bb(), b.bb(), b.bb(), b.bb(), b.bb(), b.bb()
		steps, c, r, t3 := b.tmp(U32), b.tmp(Bool), b.tmp(U64), b.tmp(U64)
		b.assign(bb0, pl(steps), use_(ci(U32, 0)))
		b.gotoBB(bb0, head)
		b.assign(head, pl(c), binop(mir.BinNe, cp(n), ci(U64, 1)))
		b.term(head, &mir.SwitchInt{Discr: mv(c), Targets: mir.NewSwitchTargets(u128s(0), []mir.BasicBlock{exit}, test)})
		b.assign(test, pl(r), binop(mir.BinRem, cp(n), ci(U64, 2)))
		b.term(test, &mir.SwitchInt{Discr: mv(r), Targets: mir.NewSwitchTargets(u128s(0), []mir.BasicBlock{even}, odd)})
		b.assign(even, pl(n), binop(mir.BinDiv, cp(n), ci(U64, 2)))
		b.gotoBB(even, inc)
		b.assign(odd, pl(t3), binop(mir.BinMul, ci(U64, 3), cp(n)))
		b.assign(odd, pl(n), binop(mir.BinAdd, cp(t3), ci(U64, 1)))
		b.gotoBB(odd, inc)
		b.assign(inc, pl(steps), binop(mir.BinAdd, cp(steps), ci(U32, 1)))
		b.gotoBB(inc, head)
		b.assign(exit, pl(0), use_(cp(steps)))
		b.ret(exit)
		w.define(collatz, b.finish(collatz))
	}
	main := w.cMain()
	{
		s := w.scBody(printf, ty.Types.I32)
		s.printf("== loops\n")
		s.printf("sum %llu %llu %llu\n", s.callFn(sum, U64, ci(U64, 0)), s.callFn(sum, U64, ci(U64, 10)), s.callFn(sum, U64, ci(U64, 3_000_000)))
		s.printf("collatz %u %u\n", s.callFn(collatz, U32, ci(U64, 27)), s.callFn(collatz, U32, ci(U64, 837799)))
		s.finishMain(main, 0)
	}
	w.expect(`== loops
sum 0 385 9000004500000500000
collatz 111 524
`, 0)
}

// scSwitchFn builds `fn name(x: T) -> i32 { match x { vals[i] => res[i], _ => dflt } }`
// as one SwitchInt (values are the bit patterns truncated to T's size).
func scSwitchFn(w *world, name string, T *ty.Ty, vals []base.Uint128, res []int64, dflt int64) base.DefId {
	I32 := ty.Types.I32
	f := w.fnDecl(name, ty.AbiRust, I32, T)
	b := w.body(I32, T)
	bb0, done := b.bb(), b.bb()
	var targets []mir.BasicBlock
	for _, r := range res {
		t := b.bb()
		b.assign(t, pl(0), use_(ci(I32, r)))
		b.gotoBB(t, done)
		targets = append(targets, t)
	}
	other := b.bb()
	b.assign(other, pl(0), use_(ci(I32, dflt)))
	b.gotoBB(other, done)
	b.term(bb0, &mir.SwitchInt{Discr: cp(b.arg(0)), Targets: mir.NewSwitchTargets(vals, targets, other)})
	b.ret(done)
	w.define(f, b.finish(f))
	return f
}

// TestScalarSwitch: a dense SwitchInt (jump table) with sparse extra
// values, and a switch on i8 values including negative ones.
//
//	fn sw(x: u32) -> i32 { match x {
//	    0 => 10, 1 => 31, 2 => 12, 3 => 43, 4 => 14, 5 => 55, 6 => 16, 7 => 77,
//	    8 => 18, 9 => 99, 10 => 20, 11 => 111, 12 => 22, 13 => 133, 14 => 24, 15 => 155,
//	    100 => -1, 1000 => -2, _ => -9 } }
//	fn sw8(x: i8) -> i32 { match x { -128 => 1, -1 => 2, 0 => 3, 1 => 4, 127 => 5, _ => 0 } }
//	main: p!("== switch\n");
//	    for x in [0u32, 1, ..., 17, 99, 100, 1000, u32::MAX] { p!("sw %u %d\n", x, sw(bb(x))); }
//	    for x in [-128i8, -127, -1, 0, 1, 2, 126, 127] { p!("sw8 %d %d\n", x as i32, sw8(bb(x))); }
func TestScalarSwitch(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	U32, I8, I32 := ty.Types.U32, ty.Types.I8, ty.Types.I32
	res := []int64{10, 31, 12, 43, 14, 55, 16, 77, 18, 99, 20, 111, 22, 133, 24, 155, -1, -2}
	sw := scSwitchFn(w, "sw", U32, u128s(0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 100, 1000), res, -9)
	sw8 := scSwitchFn(w, "sw8", I8, u128s(0x80, 0xff, 0, 1, 127), []int64{1, 2, 3, 4, 5}, 0)
	main := w.cMain()
	{
		s := w.scBody(printf, I32)
		s.printf("== switch\n")
		for _, x := range []int64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 99, 100, 1000, 0xffffffff} {
			s.printf("sw %u %d\n", ci(U32, x), s.callFn(sw, I32, ci(U32, x)))
		}
		for _, x := range []int64{-128, -127, -1, 0, 1, 2, 126, 127} {
			s.printf("sw8 %d %d\n", ci(I32, x), s.callFn(sw8, I32, ci(I8, x)))
		}
		s.finishMain(main, 0)
	}
	w.expect(`== switch
sw 0 10
sw 1 31
sw 2 12
sw 3 43
sw 4 14
sw 5 55
sw 6 16
sw 7 77
sw 8 18
sw 9 99
sw 10 20
sw 11 111
sw 12 22
sw 13 133
sw 14 24
sw 15 155
sw 16 -9
sw 17 -9
sw 99 -9
sw 100 -1
sw 1000 -2
sw 4294967295 -9
sw8 -128 1
sw8 -127 0
sw8 -1 2
sw8 0 3
sw8 1 4
sw8 2 0
sw8 126 0
sw8 127 5
`, 0)
}

// TestScalarRecursion:
//
//	fn fib(n: u32) -> u64 { if n < 2 { n as u64 } else { fib(n - 1) + fib(n - 2) } }
//	fn fact(n: u64) -> u64 { if n == 0 { 1 } else { n.wrapping_mul(fact(n - 1)) } }
//	main: p!("== rec\n"); p!("fib %llu fact %llu %llu\n", fib(bb(25)), fact(bb(20)), fact(bb(25)));
func TestScalarRecursion(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	U32, U64, Bool := ty.Types.U32, ty.Types.U64, ty.Types.Bool
	fib := w.fnDecl("fib", ty.AbiRust, U64, U32)
	{
		b := w.body(U64, U32)
		n := b.arg(0)
		bb0, base_, rec, c1, c2 := b.bb(), b.bb(), b.bb(), b.bb(), b.bb()
		c, n1, n2, r1, r2 := b.tmp(Bool), b.tmp(U32), b.tmp(U32), b.tmp(U64), b.tmp(U64)
		b.assign(bb0, pl(c), binop(mir.BinLt, cp(n), ci(U32, 2)))
		b.term(bb0, &mir.SwitchInt{Discr: mv(c), Targets: mir.NewSwitchTargets(u128s(0), []mir.BasicBlock{rec}, base_)})
		b.assign(base_, pl(0), &mir.Cast{Kind: mir.SimpleCast(mir.CastIntToInt), Operand: cp(n), Ty: U64})
		b.ret(base_)
		b.assign(rec, pl(n1), binop(mir.BinSub, cp(n), ci(U32, 1)))
		b.call(rec, w.fnOp(fib), pl(r1), c1, mv(n1))
		b.assign(c1, pl(n2), binop(mir.BinSub, cp(n), ci(U32, 2)))
		b.call(c1, w.fnOp(fib), pl(r2), c2, mv(n2))
		b.assign(c2, pl(0), binop(mir.BinAdd, mv(r1), mv(r2)))
		b.ret(c2)
		w.define(fib, b.finish(fib))
	}
	fact := w.fnDecl("fact", ty.AbiRust, U64, U64)
	{
		b := w.body(U64, U64)
		n := b.arg(0)
		bb0, one, rec, c1 := b.bb(), b.bb(), b.bb(), b.bb()
		n1, r := b.tmp(U64), b.tmp(U64)
		b.term(bb0, &mir.SwitchInt{Discr: cp(n), Targets: mir.NewSwitchTargets(u128s(0), []mir.BasicBlock{one}, rec)})
		b.assign(one, pl(0), use_(ci(U64, 1)))
		b.ret(one)
		b.assign(rec, pl(n1), binop(mir.BinSub, cp(n), ci(U64, 1)))
		b.call(rec, w.fnOp(fact), pl(r), c1, mv(n1))
		b.assign(c1, pl(0), binop(mir.BinMul, cp(n), mv(r)))
		b.ret(c1)
		w.define(fact, b.finish(fact))
	}
	main := w.cMain()
	{
		s := w.scBody(printf, ty.Types.I32)
		s.printf("== rec\n")
		s.printf("fib %llu fact %llu %llu\n", s.callFn(fib, U64, ci(U32, 25)), s.callFn(fact, U64, ci(U64, 20)), s.callFn(fact, U64, ci(U64, 25)))
		s.finishMain(main, 0)
	}
	w.expect(`== rec
fib 75025 fact 2432902008176640000 7034535277573963776
`, 0)
}
