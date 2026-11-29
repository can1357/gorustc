package codegen

// End-to-end tests of i128/u128: arithmetic (division and remainder call
// the compiler-builtins routines __udivti3/__divti3/__umodti3/__modti3,
// provided by libgcc when linking with cc), shifts, comparisons, overflow
// checks, casts to and from every integer width and the floats, and
// switches on 128-bit values.
//
// Ground truth: one Rust program (rustc --edition 2024, -O and debug
// agree), each section printed after a "== tag" line:
//
//	use std::hint::black_box as bb;
//	unsafe extern "C" { fn printf(f: *const u8, ...) -> i32; }
//	macro_rules! p { ($f:literal $(, $a:expr)*) => { unsafe { printf(concat!($f, "\0").as_ptr() $(, $a)*); } }; }
//	macro_rules! t { ($s:literal) => { concat!($s, "\0").as_ptr() }; }
//	#[inline(never)]
//	fn pr(tag: *const u8, x: u128) { p!("%s %016llx%016llx\n", tag, (x >> 64) as u64, x as u64); }
//
// The functions of each section are quoted above the test using them;
// all are #[inline(never)] and every argument goes through black_box.

import (
	"math"
	"math/big"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// i128v parses a Rust-style integer literal ("0x1234_5678", "-1000") into
// its 128-bit two's complement bit pattern.
func i128v(s string) base.Uint128 {
	n, ok := new(big.Int).SetString(s, 0)
	if !ok {
		panic("i128v: bad literal " + s)
	}
	if n.Sign() < 0 {
		n.Add(n, new(big.Int).Lsh(big.NewInt(1), 128))
	}
	lo := new(big.Int).And(n, new(big.Int).SetUint64(math.MaxUint64)).Uint64()
	hi := new(big.Int).Rsh(n, 64).Uint64()
	return base.Uint128{Hi: hi, Lo: lo}
}

// cw returns a 128-bit constant of type t from a literal.
func cw(t *ty.Ty, s string) mir.Operand {
	v := i128v(s)
	return cu128(t, v.Hi, v.Lo)
}

// i128World is a world with printf and `fn pr(tag: *const u8, x: u128)`.
type i128World struct {
	*world
	printf, pr base.DefId
}

func newI128World(t *testing.T) *i128World {
	w := newWorld(t)
	iw := &i128World{world: w, printf: w.printfDecl()}
	U128, U64, U32 := ty.Types.U128, ty.Types.U64, ty.Types.U32
	tagT := ty.NewImmPtr(ty.Types.U8)
	iw.pr = w.fnDecl("pr", ty.AbiRust, ty.Types.Unit, tagT, U128)
	s := w.scBody(iw.printf, ty.Types.Unit, tagT, U128)
	x := cp(s.arg(1))
	hi := s.cast(mir.CastIntToInt, s.bin(mir.BinShr, U128, x, ci(U32, 64)), U64)
	s.printf("%s %016llx%016llx\n", cp(s.arg(0)), hi, s.cast(mir.CastIntToInt, x, U64))
	s.finishRet(iw.pr)
	return iw
}

// body starts a body printing through the world's printf.
func (iw *i128World) sbody(ret *ty.Ty, args ...*ty.Ty) *scB {
	return iw.scBody(iw.printf, ret, args...)
}

// prOf emits pr(tag, x) in s.
func (iw *i128World) prOf(s *scB, tag string, x mir.Operand) {
	s.callFn(iw.pr, ty.Types.Unit, iw.cstr(tag), x)
}

// mainCalling defines main printing "== tag" and then calling f with each
// argument list.
func (iw *i128World) mainCalling(tag string, f base.DefId, calls [][]mir.Operand) {
	main := iw.cMain()
	s := iw.sbody(ty.Types.I32)
	s.printf("== " + tag + "\n")
	for _, args := range calls {
		s.callFn(f, ty.Types.Unit, args...)
	}
	s.finishMain(main, 0)
}

var i128Pairs = [][2]string{
	{"100", "7"}, {"0xffff_ffff_ffff_ffff_ffff_ffff_ffff_ffff", "3"}, {"0x1_0000_0000_0000_0000", "0xffff_ffff_ffff_ffff"},
	{"0x1234_5678_9abc_def0_0fed_cba9_8765_4321", "0x1_0000_0001"}, {"0x8000_0000_0000_0000_0000_0000_0000_0000", "-2"},
	{"0x8000_0000_0000_0000_0000_0000_0000_0000", "3"}, {"-1000", "7"}, {"0x2_ffff_ffff_ffff_fffd", "0xffff_ffff_ffff_ffff"},
}

// TestI128ArithUnsigned:
//
//	fn uops(a: u128, b: u128) {
//	    pr(t!("add"), a.wrapping_add(b)); pr(t!("sub"), a.wrapping_sub(b)); pr(t!("mul"), a.wrapping_mul(b));
//	    pr(t!("div"), a / b); pr(t!("rem"), a % b);
//	    pr(t!("and"), a & b); pr(t!("or"), a | b); pr(t!("xor"), a ^ b); pr(t!("not"), !a);
//	}
//	const PAIRS: [(u128, u128); 8] = [(100, 7), (u128::MAX, 3), (1 << 64, (1 << 64) - 1),
//	    (0x1234_5678_9abc_def0_0fed_cba9_8765_4321, 0x1_0000_0001), (1 << 127, (-2i128) as u128), (1 << 127, 3),
//	    ((-1000i128) as u128, 7), (u64::MAX as u128 * 3, u64::MAX as u128)];
//	main: p!("== uarith\n"); for (a, b) in PAIRS { uops(bb(a), bb(b)); }
func TestI128ArithUnsigned(t *testing.T) {
	iw := newI128World(t)
	U := ty.Types.U128
	f := iw.fnDecl("uops", ty.AbiRust, ty.Types.Unit, U, U)
	{
		s := iw.sbody(ty.Types.Unit, U, U)
		a, b := cp(s.arg(0)), cp(s.arg(1))
		for _, o := range []struct {
			tag string
			op  mir.BinOp
		}{{"add", mir.BinAdd}, {"sub", mir.BinSub}, {"mul", mir.BinMul}, {"div", mir.BinDiv}, {"rem", mir.BinRem}, {"and", mir.BinBitAnd}, {"or", mir.BinBitOr}, {"xor", mir.BinBitXor}} {
			iw.prOf(s, o.tag, s.bin(o.op, U, a, b))
		}
		iw.prOf(s, "not", s.un(mir.UnNot, U, a))
		s.finishRet(f)
	}
	var calls [][]mir.Operand
	for _, p := range i128Pairs {
		calls = append(calls, []mir.Operand{cw(U, p[0]), cw(U, p[1])})
	}
	iw.mainCalling("uarith", f, calls)
	iw.expect(`== uarith
add 0000000000000000000000000000006b
sub 0000000000000000000000000000005d
mul 000000000000000000000000000002bc
div 0000000000000000000000000000000e
rem 00000000000000000000000000000002
and 00000000000000000000000000000004
or 00000000000000000000000000000067
xor 00000000000000000000000000000063
not ffffffffffffffffffffffffffffff9b
add 00000000000000000000000000000002
sub fffffffffffffffffffffffffffffffc
mul fffffffffffffffffffffffffffffffd
div 55555555555555555555555555555555
rem 00000000000000000000000000000000
and 00000000000000000000000000000003
or ffffffffffffffffffffffffffffffff
xor fffffffffffffffffffffffffffffffc
not 00000000000000000000000000000000
add 0000000000000001ffffffffffffffff
sub 00000000000000000000000000000001
mul ffffffffffffffff0000000000000000
div 00000000000000000000000000000001
rem 00000000000000000000000000000001
and 00000000000000000000000000000000
or 0000000000000001ffffffffffffffff
xor 0000000000000001ffffffffffffffff
not fffffffffffffffeffffffffffffffff
add 123456789abcdef00fedcbaa87654322
sub 123456789abcdef00fedcba887654320
mul acf13568aaaaaa9997530eca87654321
div 00000000123456788888887787654331
rem 000000000000000000000000fffffff0
and 00000000000000000000000100000001
or 123456789abcdef00fedcba987654321
xor 123456789abcdef00fedcba887654320
not edcba9876543210ff0123456789abcde
add 7ffffffffffffffffffffffffffffffe
sub 80000000000000000000000000000002
mul 00000000000000000000000000000000
div 00000000000000000000000000000000
rem 80000000000000000000000000000000
and 80000000000000000000000000000000
or fffffffffffffffffffffffffffffffe
xor 7ffffffffffffffffffffffffffffffe
not 7fffffffffffffffffffffffffffffff
add 80000000000000000000000000000003
sub 7ffffffffffffffffffffffffffffffd
mul 80000000000000000000000000000000
div 2aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
rem 00000000000000000000000000000002
and 00000000000000000000000000000000
or 80000000000000000000000000000003
xor 80000000000000000000000000000003
not 7fffffffffffffffffffffffffffffff
add fffffffffffffffffffffffffffffc1f
sub fffffffffffffffffffffffffffffc11
mul ffffffffffffffffffffffffffffe4a8
div 24924924924924924924924924924895
rem 00000000000000000000000000000005
and 00000000000000000000000000000000
or fffffffffffffffffffffffffffffc1f
xor fffffffffffffffffffffffffffffc1f
not 000000000000000000000000000003e7
add 0000000000000003fffffffffffffffc
sub 0000000000000001fffffffffffffffe
mul fffffffffffffffa0000000000000003
div 00000000000000000000000000000003
rem 00000000000000000000000000000000
and 0000000000000000fffffffffffffffd
or 0000000000000002ffffffffffffffff
xor 00000000000000020000000000000002
not fffffffffffffffd0000000000000002
`, 0)
}

// TestI128ArithSigned:
//
//	fn iops(a: i128, b: i128) {
//	    pr(t!("add"), a.wrapping_add(b) as u128); pr(t!("sub"), a.wrapping_sub(b) as u128); pr(t!("mul"), a.wrapping_mul(b) as u128);
//	    pr(t!("div"), (a / b) as u128); pr(t!("rem"), (a % b) as u128);
//	    pr(t!("neg"), a.wrapping_neg() as u128); pr(t!("not"), !a as u128);
//	}
//	main: p!("== iarith\n"); for (a, b) in PAIRS { iops(bb(a as i128), bb(b as i128)); }
func TestI128ArithSigned(t *testing.T) {
	iw := newI128World(t)
	I, U := ty.Types.I128, ty.Types.U128
	f := iw.fnDecl("iops", ty.AbiRust, ty.Types.Unit, I, I)
	{
		s := iw.sbody(ty.Types.Unit, I, I)
		a, b := cp(s.arg(0)), cp(s.arg(1))
		u := func(o mir.Operand) mir.Operand { return s.cast(mir.CastIntToInt, o, U) }
		for _, o := range []struct {
			tag string
			op  mir.BinOp
		}{{"add", mir.BinAdd}, {"sub", mir.BinSub}, {"mul", mir.BinMul}, {"div", mir.BinDiv}, {"rem", mir.BinRem}} {
			iw.prOf(s, o.tag, u(s.bin(o.op, I, a, b)))
		}
		iw.prOf(s, "neg", u(s.un(mir.UnNeg, I, a)))
		iw.prOf(s, "not", u(s.un(mir.UnNot, I, a)))
		s.finishRet(f)
	}
	var calls [][]mir.Operand
	for _, p := range i128Pairs {
		calls = append(calls, []mir.Operand{cw(I, p[0]), cw(I, p[1])})
	}
	iw.mainCalling("iarith", f, calls)
	iw.expect(`== iarith
add 0000000000000000000000000000006b
sub 0000000000000000000000000000005d
mul 000000000000000000000000000002bc
div 0000000000000000000000000000000e
rem 00000000000000000000000000000002
neg ffffffffffffffffffffffffffffff9c
not ffffffffffffffffffffffffffffff9b
add 00000000000000000000000000000002
sub fffffffffffffffffffffffffffffffc
mul fffffffffffffffffffffffffffffffd
div 00000000000000000000000000000000
rem ffffffffffffffffffffffffffffffff
neg 00000000000000000000000000000001
not 00000000000000000000000000000000
add 0000000000000001ffffffffffffffff
sub 00000000000000000000000000000001
mul ffffffffffffffff0000000000000000
div 00000000000000000000000000000001
rem 00000000000000000000000000000001
neg ffffffffffffffff0000000000000000
not fffffffffffffffeffffffffffffffff
add 123456789abcdef00fedcbaa87654322
sub 123456789abcdef00fedcba887654320
mul acf13568aaaaaa9997530eca87654321
div 00000000123456788888887787654331
rem 000000000000000000000000fffffff0
neg edcba9876543210ff0123456789abcdf
not edcba9876543210ff0123456789abcde
add 7ffffffffffffffffffffffffffffffe
sub 80000000000000000000000000000002
mul 00000000000000000000000000000000
div 40000000000000000000000000000000
rem 00000000000000000000000000000000
neg 80000000000000000000000000000000
not 7fffffffffffffffffffffffffffffff
add 80000000000000000000000000000003
sub 7ffffffffffffffffffffffffffffffd
mul 80000000000000000000000000000000
div d5555555555555555555555555555556
rem fffffffffffffffffffffffffffffffe
neg 80000000000000000000000000000000
not 7fffffffffffffffffffffffffffffff
add fffffffffffffffffffffffffffffc1f
sub fffffffffffffffffffffffffffffc11
mul ffffffffffffffffffffffffffffe4a8
div ffffffffffffffffffffffffffffff72
rem fffffffffffffffffffffffffffffffa
neg 000000000000000000000000000003e8
not 000000000000000000000000000003e7
add 0000000000000003fffffffffffffffc
sub 0000000000000001fffffffffffffffe
mul fffffffffffffffa0000000000000003
div 00000000000000000000000000000003
rem 00000000000000000000000000000000
neg fffffffffffffffd0000000000000003
not fffffffffffffffd0000000000000002
`, 0)
}

// TestI128Shifts: shifts by variable amounts (0, 1, 63, 64, 65, 127 and
// the masked 128, 200), shift amounts of type u8 and u128, and narrow
// values shifted by u128 amounts.
//
//	fn shifts(a: u128, b: i128, s: u32) {
//	    pr(t!("shl"), a.wrapping_shl(s)); pr(t!("shr"), a.wrapping_shr(s));
//	    pr(t!("sal"), b.wrapping_shl(s) as u128); pr(t!("sar"), b.wrapping_shr(s) as u128);
//	}
//	fn shifts2(a: u128, s8: u8, s128: u128, x: u64, y: i32) {
//	    pr(t!("shl8"), a.wrapping_shl(s8 as u32)); pr(t!("shr128"), a.wrapping_shr(s128 as u32));
//	    p!("x %llx y %d\n", x.wrapping_shl(s128 as u32), y.wrapping_shr(s128 as u32));
//	}
//	main: p!("== shifts\n");
//	    for s in [0u32, 1, 63, 64, 65, 127, 128, 200] {
//	        shifts(bb(0x8123_4567_89ab_cdef_fedc_ba98_7654_3211), bb(-0x7123_4567_89ab_cdef_fedc_ba98_7654_3211), bb(s)); }
//	    for (s8, s128) in [(0u8, 0u128), (70, 1 << 64), (130, (1 << 100) | 65), (255, u128::MAX)] {
//	        shifts2(bb(0x8123_4567_89ab_cdef_fedc_ba98_7654_3211), bb(s8), bb(s128), bb(0x8000_0000_0000_0001), bb(-1024)); }
func TestI128Shifts(t *testing.T) {
	iw := newI128World(t)
	I, U, U32, U8, U64, I32 := ty.Types.I128, ty.Types.U128, ty.Types.U32, ty.Types.U8, ty.Types.U64, ty.Types.I32
	f := iw.fnDecl("shifts", ty.AbiRust, ty.Types.Unit, U, I, U32)
	{
		s := iw.sbody(ty.Types.Unit, U, I, U32)
		a, b, sh := cp(s.arg(0)), cp(s.arg(1)), cp(s.arg(2))
		iw.prOf(s, "shl", s.bin(mir.BinShl, U, a, sh))
		iw.prOf(s, "shr", s.bin(mir.BinShr, U, a, sh))
		iw.prOf(s, "sal", s.cast(mir.CastIntToInt, s.bin(mir.BinShl, I, b, sh), U))
		iw.prOf(s, "sar", s.cast(mir.CastIntToInt, s.bin(mir.BinShr, I, b, sh), U))
		s.finishRet(f)
	}
	f2 := iw.fnDecl("shifts2", ty.AbiRust, ty.Types.Unit, U, U8, U, U64, I32)
	{
		s := iw.sbody(ty.Types.Unit, U, U8, U, U64, I32)
		a, s8, s128, x, y := cp(s.arg(0)), cp(s.arg(1)), cp(s.arg(2)), cp(s.arg(3)), cp(s.arg(4))
		iw.prOf(s, "shl8", s.bin(mir.BinShl, U, a, s8))
		iw.prOf(s, "shr128", s.bin(mir.BinShr, U, a, s128))
		s.printf("x %llx y %d\n", s.bin(mir.BinShl, U64, x, s128), s.bin(mir.BinShr, I32, y, s128))
		s.finishRet(f2)
	}
	main := iw.cMain()
	{
		s := iw.sbody(I32)
		s.printf("== shifts\n")
		for _, n := range []int64{0, 1, 63, 64, 65, 127, 128, 200} {
			s.callFn(f, ty.Types.Unit, cw(U, "0x8123_4567_89ab_cdef_fedc_ba98_7654_3211"), cw(I, "-0x7123_4567_89ab_cdef_fedc_ba98_7654_3211"), ci(U32, n))
		}
		for _, p := range []struct {
			s8   int64
			s128 string
		}{{0, "0"}, {70, "0x1_0000_0000_0000_0000"}, {130, "0x10_0000_0000_0000_0000_0000_0041"}, {255, "-1"}} {
			s.callFn(f2, ty.Types.Unit, cw(U, "0x8123_4567_89ab_cdef_fedc_ba98_7654_3211"), ci(U8, p.s8), cw(U, p.s128), ci(U64, -0x7fff_ffff_ffff_ffff), ci(I32, -1024))
		}
		s.finishMain(main, 0)
	}
	iw.expect(`== shifts
shl 8123456789abcdeffedcba9876543211
shr 8123456789abcdeffedcba9876543211
sal 8edcba98765432100123456789abcdef
sar 8edcba98765432100123456789abcdef
shl 02468acf13579bdffdb97530eca86422
shr 4091a2b3c4d5e6f7ff6e5d4c3b2a1908
sal 1db97530eca8642002468acf13579bde
sar c76e5d4c3b2a19080091a2b3c4d5e6f7
shl ff6e5d4c3b2a19088000000000000000
shr 000000000000000102468acf13579bdf
sal 0091a2b3c4d5e6f78000000000000000
sar ffffffffffffffff1db97530eca86420
shl fedcba98765432110000000000000000
shr 00000000000000008123456789abcdef
sal 0123456789abcdef0000000000000000
sar ffffffffffffffff8edcba9876543210
shl fdb97530eca864220000000000000000
shr 00000000000000004091a2b3c4d5e6f7
sal 02468acf13579bde0000000000000000
sar ffffffffffffffffc76e5d4c3b2a1908
shl 80000000000000000000000000000000
shr 00000000000000000000000000000001
sal 80000000000000000000000000000000
sar ffffffffffffffffffffffffffffffff
shl 8123456789abcdeffedcba9876543211
shr 8123456789abcdeffedcba9876543211
sal 8edcba98765432100123456789abcdef
sar 8edcba98765432100123456789abcdef
shl dcba9876543211000000000000000000
shr 0000000000000000008123456789abcd
sal 23456789abcdef000000000000000000
sar ffffffffffffffffff8edcba98765432
shl8 8123456789abcdeffedcba9876543211
shr128 8123456789abcdeffedcba9876543211
x 8000000000000001 y -1024
shl8 b72ea61d950c84400000000000000000
shr128 8123456789abcdeffedcba9876543211
x 8000000000000001 y -1024
shl8 048d159e26af37bffb72ea61d950c844
shr128 00000000000000004091a2b3c4d5e6f7
x 2 y -512
shl8 80000000000000000000000000000000
shr128 00000000000000000000000000000001
x 8000000000000000 y -1
`, 0)
}

// TestI128Compare: every comparison and three-way Cmp, unsigned and
// signed, on values differing in the high half, the low half or the sign.
//
//	fn cmps(a: u128, b: u128) {
//	    let (c, d) = (a as i128, b as i128);
//	    p!("u eq%d ne%d lt%d le%d gt%d ge%d c%d\n", (a == b) as i32, (a != b) as i32, (a < b) as i32, (a <= b) as i32, (a > b) as i32, (a >= b) as i32, a.cmp(&b) as i8 as i32);
//	    p!("i eq%d ne%d lt%d le%d gt%d ge%d c%d\n", (c == d) as i32, ... same for c, d);
//	}
//	const CPAIRS: [(u128, u128); 8] = [(0, 1), (u128::MAX, 0), (1 << 64, (1 << 64) - 1), (0xdead_beef, 0xdead_beef), (1 << 127, 1),
//	    ((1 << 127) | 5, (1 << 127) | 4), (5 << 64, 6), (u128::MAX, u128::MAX - 1)];
//	main: p!("== cmp\n"); for (a, b) in CPAIRS { cmps(bb(a), bb(b)); }
func TestI128Compare(t *testing.T) {
	iw := newI128World(t)
	I, U, I32, I8, Bool := ty.Types.I128, ty.Types.U128, ty.Types.I32, ty.Types.I8, ty.Types.Bool
	f := iw.fnDecl("cmps", ty.AbiRust, ty.Types.Unit, U, U)
	{
		s := iw.sbody(ty.Types.Unit, U, U)
		a, b := cp(s.arg(0)), cp(s.arg(1))
		c, d := s.cast(mir.CastIntToInt, a, I), s.cast(mir.CastIntToInt, b, I)
		for _, p := range []struct {
			pre  string
			x, y mir.Operand
		}{{"u", a, b}, {"i", c, d}} {
			cmp := func(op mir.BinOp) mir.Operand { return s.cast(mir.CastIntToInt, s.bin(op, Bool, p.x, p.y), I32) }
			s.printf(p.pre+" eq%d ne%d lt%d le%d gt%d ge%d c%d\n", cmp(mir.BinEq), cmp(mir.BinNe), cmp(mir.BinLt), cmp(mir.BinLe), cmp(mir.BinGt), cmp(mir.BinGe),
				s.cast(mir.CastIntToInt, s.bin(mir.BinCmp, I8, p.x, p.y), I32))
		}
		s.finishRet(f)
	}
	var calls [][]mir.Operand
	for _, p := range [][2]string{{"0", "1"}, {"-1", "0"}, {"0x1_0000_0000_0000_0000", "0xffff_ffff_ffff_ffff"}, {"0xdead_beef", "0xdead_beef"},
		{"0x8000_0000_0000_0000_0000_0000_0000_0000", "1"}, {"0x8000_0000_0000_0000_0000_0000_0000_0005", "0x8000_0000_0000_0000_0000_0000_0000_0004"},
		{"0x5_0000_0000_0000_0000", "6"}, {"-1", "-2"}} {
		calls = append(calls, []mir.Operand{cw(U, p[0]), cw(U, p[1])})
	}
	iw.mainCalling("cmp", f, calls)
	iw.expect(`== cmp
u eq0 ne1 lt1 le1 gt0 ge0 c-1
i eq0 ne1 lt1 le1 gt0 ge0 c-1
u eq0 ne1 lt0 le0 gt1 ge1 c1
i eq0 ne1 lt1 le1 gt0 ge0 c-1
u eq0 ne1 lt0 le0 gt1 ge1 c1
i eq0 ne1 lt0 le0 gt1 ge1 c1
u eq1 ne0 lt0 le1 gt0 ge1 c0
i eq1 ne0 lt0 le1 gt0 ge1 c0
u eq0 ne1 lt0 le0 gt1 ge1 c1
i eq0 ne1 lt1 le1 gt0 ge0 c-1
u eq0 ne1 lt0 le0 gt1 ge1 c1
i eq0 ne1 lt0 le0 gt1 ge1 c1
u eq0 ne1 lt0 le0 gt1 ge1 c1
i eq0 ne1 lt0 le0 gt1 ge1 c1
u eq0 ne1 lt0 le0 gt1 ge1 c1
i eq0 ne1 lt0 le0 gt1 ge1 c1
`, 0)
}

// TestI128Overflow: AddWithOverflow/SubWithOverflow/MulWithOverflow on
// u128 and i128.
//
//	fn ovf(a: u128, b: u128) {
//	    let (c, d) = (a as i128, b as i128);
//	    let (r, o) = a.overflowing_add(b); pr(t!("uadd"), r);
//	    let (r2, o2) = a.overflowing_sub(b); pr(t!("usub"), r2);
//	    let (r3, o3) = a.overflowing_mul(b); pr(t!("umul"), r3);
//	    p!("u %d %d %d\n", o as i32, o2 as i32, o3 as i32);
//	    let (r, o) = c.overflowing_add(d); pr(t!("iadd"), r as u128);
//	    let (r2, o2) = c.overflowing_sub(d); pr(t!("isub"), r2 as u128);
//	    let (r3, o3) = c.overflowing_mul(d); pr(t!("imul"), r3 as u128);
//	    p!("i %d %d %d\n", o as i32, o2 as i32, o3 as i32);
//	}
//	const OPAIRS: [(u128, u128); 9] = [(u128::MAX, 1), (1 << 64, 1 << 64), (1 << 63, 2), (i128::MAX as u128, 1), (1 << 127, u128::MAX),
//	    (3, 5), (1 << 64, (1 << 64) - 1), ((-3i128) as u128, (-5i128) as u128), (0xffff_ffff_ffff_ffff, 0xffff_ffff_ffff_ffff)];
//	main: p!("== ovf\n"); for (a, b) in OPAIRS { ovf(bb(a), bb(b)); }
func TestI128OverflowUnsigned(t *testing.T) { i128OverflowTest(t, false) }

func TestI128OverflowSigned(t *testing.T) {
	i128OverflowTest(t, true)
}

// i128OverflowTest runs the unsigned or the signed half of ovf and keeps
// the matching lines of the expected output.
func i128OverflowTest(t *testing.T, signed bool) {
	iw := newI128World(t)
	I, U, I32, Bool := ty.Types.I128, ty.Types.U128, ty.Types.I32, ty.Types.Bool
	f := iw.fnDecl("ovf", ty.AbiRust, ty.Types.Unit, U, U)
	pre := "u"
	if signed {
		pre = "i"
	}
	{
		s := iw.sbody(ty.Types.Unit, U, U)
		T, x, y := U, cp(s.arg(0)), cp(s.arg(1))
		if signed {
			T, x, y = I, s.cast(mir.CastIntToInt, x, I), s.cast(mir.CastIntToInt, y, I)
		}
		var flags []mir.Operand
		for _, o := range []struct {
			tag string
			op  mir.BinOp
		}{{"add", mir.BinAddWithOverflow}, {"sub", mir.BinSubWithOverflow}, {"mul", mir.BinMulWithOverflow}} {
			r := s.let(ty.NewTup(T, Bool), binop(o.op, x, y))
			iw.prOf(s, pre+o.tag, s.cast(mir.CastIntToInt, cp(r, fld(0, T)), U))
			flags = append(flags, s.cast(mir.CastIntToInt, cp(r, fld(1, Bool)), I32))
		}
		s.printf(pre+" %d %d %d\n", flags...)
		s.finishRet(f)
	}
	var calls [][]mir.Operand
	for _, p := range [][2]string{{"-1", "1"}, {"0x1_0000_0000_0000_0000", "0x1_0000_0000_0000_0000"}, {"0x8000_0000_0000_0000", "2"},
		{"0x7fff_ffff_ffff_ffff_ffff_ffff_ffff_ffff", "1"}, {"0x8000_0000_0000_0000_0000_0000_0000_0000", "-1"}, {"3", "5"},
		{"0x1_0000_0000_0000_0000", "0xffff_ffff_ffff_ffff"}, {"-3", "-5"}, {"0xffff_ffff_ffff_ffff", "0xffff_ffff_ffff_ffff"}} {
		calls = append(calls, []mir.Operand{cw(U, p[0]), cw(U, p[1])})
	}
	iw.mainCalling("ovf", f, calls)
	var want strings.Builder
	for _, l := range strings.SplitAfter(i128OvfWant, "\n") {
		if strings.HasPrefix(l, "==") || strings.HasPrefix(l, pre) {
			want.WriteString(l)
		}
	}
	iw.expect(want.String(), 0)
}

// i128OvfWant is the output of the whole ovf function.
var i128OvfWant = `== ovf
uadd 00000000000000000000000000000000
usub fffffffffffffffffffffffffffffffe
umul ffffffffffffffffffffffffffffffff
u 1 0 0
iadd 00000000000000000000000000000000
isub fffffffffffffffffffffffffffffffe
imul ffffffffffffffffffffffffffffffff
i 0 0 0
uadd 00000000000000020000000000000000
usub 00000000000000000000000000000000
umul 00000000000000000000000000000000
u 0 0 1
iadd 00000000000000020000000000000000
isub 00000000000000000000000000000000
imul 00000000000000000000000000000000
i 0 0 1
uadd 00000000000000008000000000000002
usub 00000000000000007ffffffffffffffe
umul 00000000000000010000000000000000
u 0 0 0
iadd 00000000000000008000000000000002
isub 00000000000000007ffffffffffffffe
imul 00000000000000010000000000000000
i 0 0 0
uadd 80000000000000000000000000000000
usub 7ffffffffffffffffffffffffffffffe
umul 7fffffffffffffffffffffffffffffff
u 0 0 0
iadd 80000000000000000000000000000000
isub 7ffffffffffffffffffffffffffffffe
imul 7fffffffffffffffffffffffffffffff
i 1 0 0
uadd 7fffffffffffffffffffffffffffffff
usub 80000000000000000000000000000001
umul 80000000000000000000000000000000
u 1 1 1
iadd 7fffffffffffffffffffffffffffffff
isub 80000000000000000000000000000001
imul 80000000000000000000000000000000
i 1 0 1
uadd 00000000000000000000000000000008
usub fffffffffffffffffffffffffffffffe
umul 0000000000000000000000000000000f
u 0 1 0
iadd 00000000000000000000000000000008
isub fffffffffffffffffffffffffffffffe
imul 0000000000000000000000000000000f
i 0 0 0
uadd 0000000000000001ffffffffffffffff
usub 00000000000000000000000000000001
umul ffffffffffffffff0000000000000000
u 0 0 0
iadd 0000000000000001ffffffffffffffff
isub 00000000000000000000000000000001
imul ffffffffffffffff0000000000000000
i 0 0 1
uadd fffffffffffffffffffffffffffffff8
usub 00000000000000000000000000000002
umul 0000000000000000000000000000000f
u 1 0 1
iadd fffffffffffffffffffffffffffffff8
isub 00000000000000000000000000000002
imul 0000000000000000000000000000000f
i 0 0 0
uadd 0000000000000001fffffffffffffffe
usub 00000000000000000000000000000000
umul fffffffffffffffe0000000000000001
u 0 0 0
iadd 0000000000000001fffffffffffffffe
isub 00000000000000000000000000000000
imul fffffffffffffffe0000000000000001
i 0 0 1
`

// TestI128CastToNarrow: i128/u128 to every narrower integer type.
//
//	fn to(x: i128) {
//	    p!("%d %d %d %lld %lld %u %u %u %llu %llu\n", (x as i8) as i32, (x as i16) as i32, x as i32, x as i64, x as isize as i64, (x as u8) as u32, (x as u16) as u32, x as u32, x as u64, x as usize as u64);
//	    let u = x as u128;
//	    p!(same format, same casts of u);
//	}
//	const TOV: [i128; 6] = [0, -1, 0x1234_5678_9abc_def0_8765_4321_8000_80ff, i128::MIN, i128::MAX, 0xffff_ffff_7fff_ff7f];
//	main: p!("== to\n"); for v in TOV { to(bb(v)); }
func TestI128CastToNarrow(t *testing.T) {
	iw := newI128World(t)
	I, U, I32, I64, U32, U64 := ty.Types.I128, ty.Types.U128, ty.Types.I32, ty.Types.I64, ty.Types.U32, ty.Types.U64
	f := iw.fnDecl("to", ty.AbiRust, ty.Types.Unit, I)
	{
		s := iw.sbody(ty.Types.Unit, I)
		x := cp(s.arg(0))
		for _, v := range []mir.Operand{x, s.cast(mir.CastIntToInt, x, U)} {
			c := func(t *ty.Ty) mir.Operand { return s.cast(mir.CastIntToInt, v, t) }
			cc := func(t, t2 *ty.Ty) mir.Operand { return s.cast(mir.CastIntToInt, c(t), t2) }
			s.printf("%d %d %d %lld %lld %u %u %u %llu %llu\n", cc(ty.Types.I8, I32), cc(ty.Types.I16, I32), c(I32), c(I64), cc(ty.Types.Isize, I64),
				cc(ty.Types.U8, U32), cc(ty.Types.U16, U32), c(U32), c(U64), cc(ty.Types.Usize, U64))
		}
		s.finishRet(f)
	}
	var calls [][]mir.Operand
	for _, v := range []string{"0", "-1", "0x1234_5678_9abc_def0_8765_4321_8000_80ff", "-0x8000_0000_0000_0000_0000_0000_0000_0000",
		"0x7fff_ffff_ffff_ffff_ffff_ffff_ffff_ffff", "0xffff_ffff_7fff_ff7f"} {
		calls = append(calls, []mir.Operand{cw(I, v)})
	}
	iw.mainCalling("to", f, calls)
	iw.expect(`== to
0 0 0 0 0 0 0 0 0 0
0 0 0 0 0 0 0 0 0 0
-1 -1 -1 -1 -1 255 65535 4294967295 18446744073709551615 18446744073709551615
-1 -1 -1 -1 -1 255 65535 4294967295 18446744073709551615 18446744073709551615
-1 -32513 -2147450625 -8690466094781005569 -8690466094781005569 255 33023 2147516671 9756277978928546047 9756277978928546047
-1 -32513 -2147450625 -8690466094781005569 -8690466094781005569 255 33023 2147516671 9756277978928546047 9756277978928546047
0 0 0 0 0 0 0 0 0 0
0 0 0 0 0 0 0 0 0 0
-1 -1 -1 -1 -1 255 65535 4294967295 18446744073709551615 18446744073709551615
-1 -1 -1 -1 -1 255 65535 4294967295 18446744073709551615 18446744073709551615
127 -129 2147483519 -2147483777 -2147483777 127 65407 2147483519 18446744071562067839 18446744071562067839
127 -129 2147483519 -2147483777 -2147483777 127 65407 2147483519 18446744071562067839 18446744071562067839
`, 0)
}

// TestI128CastFromNarrow: every integer width to i128/u128 (sign or zero
// extension by the source type).
//
//	fn from(v: i64) {
//	    pr(t!("i8"), (v as i8) as i128 as u128); pr(t!("u8"), (v as u8) as u128);
//	    pr(t!("i16"), (v as i16) as u128); pr(t!("u16"), (v as u16) as i128 as u128);
//	    pr(t!("i32"), (v as i32) as i128 as u128); pr(t!("u32"), (v as u32) as u128);
//	    pr(t!("i64"), v as u128); pr(t!("u64"), (v as u64) as i128 as u128);
//	    pr(t!("isize"), (v as isize) as i128 as u128); pr(t!("usize"), (v as usize) as u128);
//	}
//	main: p!("== from\n"); for v in [-1i64, 0x7f80, -0x8001, 0x1_8000_0000, i64::MIN] { from(bb(v)); }
func TestI128CastFromNarrow(t *testing.T) {
	iw := newI128World(t)
	I, U, I64 := ty.Types.I128, ty.Types.U128, ty.Types.I64
	f := iw.fnDecl("from", ty.AbiRust, ty.Types.Unit, I64)
	{
		s := iw.sbody(ty.Types.Unit, I64)
		v := cp(s.arg(0))
		for _, p := range []struct {
			tag   string
			viaI  bool
			isI64 bool
		}{{"i8", true, false}, {"u8", false, false}, {"i16", false, false}, {"u16", true, false}, {"i32", true, false}, {"u32", false, false},
			{"i64", false, true}, {"u64", true, false}, {"isize", true, false}, {"usize", false, false}} {
			x := v
			if !p.isI64 {
				x = s.cast(mir.CastIntToInt, v, scIntTypes[p.tag])
			}
			if p.viaI {
				x = s.cast(mir.CastIntToInt, s.cast(mir.CastIntToInt, x, I), U)
			} else {
				x = s.cast(mir.CastIntToInt, x, U)
			}
			iw.prOf(s, p.tag, x)
		}
		s.finishRet(f)
	}
	var calls [][]mir.Operand
	for _, v := range []int64{-1, 0x7f80, -0x8001, 0x1_8000_0000, math.MinInt64} {
		calls = append(calls, []mir.Operand{ci(I64, v)})
	}
	iw.mainCalling("from", f, calls)
	iw.expect(`== from
i8 ffffffffffffffffffffffffffffffff
u8 000000000000000000000000000000ff
i16 ffffffffffffffffffffffffffffffff
u16 0000000000000000000000000000ffff
i32 ffffffffffffffffffffffffffffffff
u32 000000000000000000000000ffffffff
i64 ffffffffffffffffffffffffffffffff
u64 0000000000000000ffffffffffffffff
isize ffffffffffffffffffffffffffffffff
usize 0000000000000000ffffffffffffffff
i8 ffffffffffffffffffffffffffffff80
u8 00000000000000000000000000000080
i16 00000000000000000000000000007f80
u16 00000000000000000000000000007f80
i32 00000000000000000000000000007f80
u32 00000000000000000000000000007f80
i64 00000000000000000000000000007f80
u64 00000000000000000000000000007f80
isize 00000000000000000000000000007f80
usize 00000000000000000000000000007f80
i8 ffffffffffffffffffffffffffffffff
u8 000000000000000000000000000000ff
i16 00000000000000000000000000007fff
u16 00000000000000000000000000007fff
i32 ffffffffffffffffffffffffffff7fff
u32 000000000000000000000000ffff7fff
i64 ffffffffffffffffffffffffffff7fff
u64 0000000000000000ffffffffffff7fff
isize ffffffffffffffffffffffffffff7fff
usize 0000000000000000ffffffffffff7fff
i8 00000000000000000000000000000000
u8 00000000000000000000000000000000
i16 00000000000000000000000000000000
u16 00000000000000000000000000000000
i32 ffffffffffffffffffffffff80000000
u32 00000000000000000000000080000000
i64 00000000000000000000000180000000
u64 00000000000000000000000180000000
isize 00000000000000000000000180000000
usize 00000000000000000000000180000000
i8 00000000000000000000000000000000
u8 00000000000000000000000000000000
i16 00000000000000000000000000000000
u16 00000000000000000000000000000000
i32 00000000000000000000000000000000
u32 00000000000000000000000000000000
i64 ffffffffffffffff8000000000000000
u64 00000000000000008000000000000000
isize ffffffffffffffff8000000000000000
usize 00000000000000008000000000000000
`, 0)
}

// TestI128CastFloatToInt: f64/f32 to u128/i128, saturating, NaN -> 0.
//
//	fn f2w(x: f64, y: f32) {
//	    pr(t!("f64u"), x as u128); pr(t!("f64i"), x as i128 as u128);
//	    pr(t!("f32u"), y as u128); pr(t!("f32i"), y as i128 as u128);
//	}
//	const FV: [f64; 17] = [0.0, -1.5, 1.5, 1e19, 18446744073709551616.0, 3.4e38, 1e39, -1e39, 1.7e38, -1.7e38, 1.7014118346046923e38,
//	    3.402823669209385e38, f64::NAN, f64::INFINITY, f64::NEG_INFINITY, 1e300, 123456789012345678901234567890.0];
//	main: p!("== f2w\n"); for v in FV { f2w(bb(v), bb(v as f32)); }
func TestI128CastFloatToInt(t *testing.T) {
	iw := newI128World(t)
	I, U, F64, F32 := ty.Types.I128, ty.Types.U128, ty.Types.F64, ty.Types.F32
	f := iw.fnDecl("f2w", ty.AbiRust, ty.Types.Unit, F64, F32)
	{
		s := iw.sbody(ty.Types.Unit, F64, F32)
		x, y := cp(s.arg(0)), cp(s.arg(1))
		iw.prOf(s, "f64u", s.cast(mir.CastFloatToInt, x, U))
		iw.prOf(s, "f64i", s.cast(mir.CastIntToInt, s.cast(mir.CastFloatToInt, x, I), U))
		iw.prOf(s, "f32u", s.cast(mir.CastFloatToInt, y, U))
		iw.prOf(s, "f32i", s.cast(mir.CastIntToInt, s.cast(mir.CastFloatToInt, y, I), U))
		s.finishRet(f)
	}
	var calls [][]mir.Operand
	for _, v := range []float64{0, -1.5, 1.5, 1e19, 18446744073709551616.0, 3.4e38, 1e39, -1e39, 1.7e38, -1.7e38, 1.7014118346046923e38,
		3.402823669209385e38, math.NaN(), math.Inf(1), math.Inf(-1), 1e300, 123456789012345678901234567890.0} {
		calls = append(calls, []mir.Operand{cf64(v), cf32(float32(v))})
	}
	iw.mainCalling("f2w", f, calls)
	iw.expect(`== f2w
f64u 00000000000000000000000000000000
f64i 00000000000000000000000000000000
f32u 00000000000000000000000000000000
f32i 00000000000000000000000000000000
f64u 00000000000000000000000000000000
f64i ffffffffffffffffffffffffffffffff
f32u 00000000000000000000000000000000
f32i ffffffffffffffffffffffffffffffff
f64u 00000000000000000000000000000001
f64i 00000000000000000000000000000001
f32u 00000000000000000000000000000001
f32i 00000000000000000000000000000001
f64u 00000000000000008ac7230489e80000
f64i 00000000000000008ac7230489e80000
f32u 00000000000000008ac7230000000000
f32i 00000000000000008ac7230000000000
f64u 00000000000000010000000000000000
f64i 00000000000000010000000000000000
f32u 00000000000000010000000000000000
f32i 00000000000000010000000000000000
f64u ffc99e3c66fd68000000000000000000
f64i 7fffffffffffffffffffffffffffffff
f32u ffc99e00000000000000000000000000
f32i 7fffffffffffffffffffffffffffffff
f64u ffffffffffffffffffffffffffffffff
f64i 7fffffffffffffffffffffffffffffff
f32u ffffffffffffffffffffffffffffffff
f32i 7fffffffffffffffffffffffffffffff
f64u 00000000000000000000000000000000
f64i 80000000000000000000000000000000
f32u 00000000000000000000000000000000
f32i 80000000000000000000000000000000
f64u 7fe4cf1e337eb4000000000000000000
f64i 7fe4cf1e337eb4000000000000000000
f32u 7fe4cf00000000000000000000000000
f32i 7fe4cf00000000000000000000000000
f64u 00000000000000000000000000000000
f64i 801b30e1cc814c000000000000000000
f32u 00000000000000000000000000000000
f32i 801b3100000000000000000000000000
f64u 80000000000000000000000000000000
f64i 7fffffffffffffffffffffffffffffff
f32u 80000000000000000000000000000000
f32i 7fffffffffffffffffffffffffffffff
f64u ffffffffffffffffffffffffffffffff
f64i 7fffffffffffffffffffffffffffffff
f32u ffffffffffffffffffffffffffffffff
f32i 7fffffffffffffffffffffffffffffff
f64u 00000000000000000000000000000000
f64i 00000000000000000000000000000000
f32u 00000000000000000000000000000000
f32i 00000000000000000000000000000000
f64u ffffffffffffffffffffffffffffffff
f64i 7fffffffffffffffffffffffffffffff
f32u ffffffffffffffffffffffffffffffff
f32i 7fffffffffffffffffffffffffffffff
f64u 00000000000000000000000000000000
f64i 80000000000000000000000000000000
f32u 00000000000000000000000000000000
f32i 80000000000000000000000000000000
f64u ffffffffffffffffffffffffffffffff
f64i 7fffffffffffffffffffffffffffffff
f32u ffffffffffffffffffffffffffffffff
f32i 7fffffffffffffffffffffffffffffff
f64u 000000018ee90ff6c373e00000000000
f64i 000000018ee90ff6c373e00000000000
f32u 000000018ee910000000000000000000
f32i 000000018ee910000000000000000000
`, 0)
}

// TestI128CastIntToFloat: u128/i128 to f64/f32 with rounding, including
// values that round up to 2^128 (f32 infinity).
//
//	fn w2f(x: u128, y: i128) { p!("%.17g %.17g %.9g %.9g\n", x as f64, y as f64, (x as f32) as f64, (y as f32) as f64); }
//	const WV: [u128; 10] = [0, 1, u128::MAX, 1 << 127, (1 << 64) + 1, ((1 << 53) + 1) << 40, 0xffff_ff80_0000_0000_0000_0000_0000_0000,
//	    0xffff_ff7f_ffff_ffff_ffff_ffff_ffff_ffff, 123456789012345678901234567890, (-123456789012345678901234567890i128) as u128];
//	main: p!("== w2f\n"); for v in WV { w2f(bb(v), bb(v as i128)); }
func TestI128CastIntToFloat(t *testing.T) {
	iw := newI128World(t)
	I, U, F64, F32 := ty.Types.I128, ty.Types.U128, ty.Types.F64, ty.Types.F32
	f := iw.fnDecl("w2f", ty.AbiRust, ty.Types.Unit, U, I)
	{
		s := iw.sbody(ty.Types.Unit, U, I)
		x, y := cp(s.arg(0)), cp(s.arg(1))
		tf32 := func(o mir.Operand) mir.Operand {
			return s.cast(mir.CastFloatToFloat, s.cast(mir.CastIntToFloat, o, F32), F64)
		}
		s.printf("%.17g %.17g %.9g %.9g\n", s.cast(mir.CastIntToFloat, x, F64), s.cast(mir.CastIntToFloat, y, F64), tf32(x), tf32(y))
		s.finishRet(f)
	}
	var calls [][]mir.Operand
	for _, v := range []string{"0", "1", "-1", "0x8000_0000_0000_0000_0000_0000_0000_0000", "0x1_0000_0000_0000_0001", "0x2000_0000_0000_0100_0000_0000",
		"0xffff_ff80_0000_0000_0000_0000_0000_0000", "0xffff_ff7f_ffff_ffff_ffff_ffff_ffff_ffff", "123456789012345678901234567890", "-123456789012345678901234567890"} {
		calls = append(calls, []mir.Operand{cw(U, v), cw(I, v)})
	}
	iw.mainCalling("w2f", f, calls)
	iw.expect(`== w2f
0 0 0 0
1 1 1 1
3.4028236692093846e+38 -1 inf -1
1.7014118346046923e+38 -1.7014118346046923e+38 1.70141183e+38 -1.70141183e+38
1.8446744073709552e+19 1.8446744073709552e+19 1.84467441e+19 1.84467441e+19
9.9035203142830422e+27 9.9035203142830422e+27 9.90352031e+27 9.90352031e+27
3.4028235677973366e+38 -1.0141204801825835e+31 inf -1.01412048e+31
3.4028235677973366e+38 -1.0141204801825835e+31 3.40282347e+38 -1.01412048e+31
1.2345678901234568e+29 1.2345678901234568e+29 1.23456789e+29 1.23456789e+29
3.4028236679748167e+38 -1.2345678901234568e+29 inf -1.23456789e+29
`, 0)
}

// TestI128Switch: SwitchInt on u128 and i128 discriminants with values
// beyond 64 bits.
//
//	fn swu(x: u128) -> i32 { match x { 0 => 1, 0x1_0000_0000_0000_0000 => 2, u128::MAX => 3, 0x1234_5678_9abc_def0_1111_2222_3333_4444 => 4, 5 => 5, _ => 0 } }
//	fn swi(x: i128) -> i32 { match x { -1 => 1, i128::MIN => 2, 0 => 3, _ => 0 } }
//	main: p!("== switch\n");
//	    for v in [0u128, 1, 5, 1 << 64, (1 << 64) + 5, u128::MAX, 0x1234_5678_9abc_def0_1111_2222_3333_4444, 0x1234_5678_9abc_def0] {
//	        p!("%d %d\n", swu(bb(v)), swi(bb(v as i128))); }
func TestI128Switch(t *testing.T) {
	iw := newI128World(t)
	I, U, I32 := ty.Types.I128, ty.Types.U128, ty.Types.I32
	vals := func(ss ...string) []base.Uint128 {
		var out []base.Uint128
		for _, s := range ss {
			out = append(out, i128v(s))
		}
		return out
	}
	swu := scSwitchFn(iw.world, "swu", U, vals("0", "0x1_0000_0000_0000_0000", "-1", "0x1234_5678_9abc_def0_1111_2222_3333_4444", "5"), []int64{1, 2, 3, 4, 5}, 0)
	swi := scSwitchFn(iw.world, "swi", I, vals("-1", "-0x8000_0000_0000_0000_0000_0000_0000_0000", "0"), []int64{1, 2, 3}, 0)
	main := iw.cMain()
	{
		s := iw.sbody(I32)
		s.printf("== switch\n")
		for _, v := range []string{"0", "1", "5", "0x1_0000_0000_0000_0000", "0x1_0000_0000_0000_0005", "-1", "0x1234_5678_9abc_def0_1111_2222_3333_4444", "0x1234_5678_9abc_def0"} {
			s.printf("%d %d\n", s.callFn(swu, I32, cw(U, v)), s.callFn(swi, I32, cw(I, v)))
		}
		s.finishMain(main, 0)
	}
	iw.expect(`== switch
1 3
0 0
5 0
2 0
0 0
3 1
4 0
0 0
`, 0)
}
