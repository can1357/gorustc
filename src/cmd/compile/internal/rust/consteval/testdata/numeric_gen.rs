// Generator for numeric.txt, the oracle table of const-eval scalar semantics.
// Every result is computed by rustc's const evaluator (in `const` items) and
// printed at runtime. Regenerate with:
//
//   rustc --edition 2024 -O numeric_gen.rs -o numeric_gen && ./numeric_gen > numeric.txt
//
// (nightly-2026-11-08; the intrinsics need `core_intrinsics`, the f16/f128
// sections `f16` and `f128`.)
#![feature(core_intrinsics, f16, f128)]
#![allow(internal_features, arithmetic_overflow, unused_unsafe)]

use core::intrinsics as ci;

macro_rules! tab1 {
    ($V:ident, $N:ident, $ty:ty, $z:expr, |$a:ident| $e:expr) => {{
        const T: [$ty; $N] = {
            let mut o = [$z; $N];
            let mut i = 0;
            while i < $N {
                let $a = $V[i];
                o[i] = $e;
                i += 1;
            }
            o
        };
        T
    }};
}

macro_rules! tab2 {
    ($V:ident, $W:ident, $N:ident, $M:ident, $ty:ty, $z:expr, |$a:ident, $b:ident| $e:expr) => {{
        const T: [[$ty; $M]; $N] = {
            let mut o = [[$z; $M]; $N];
            let mut i = 0;
            while i < $N {
                let mut j = 0;
                while j < $M {
                    let $a = $V[i];
                    let $b = $W[j];
                    o[i][j] = $e;
                    j += 1;
                }
                i += 1;
            }
            o
        };
        T
    }};
}

macro_rules! int_section {
    ($t:ident, $u:ident, [$($v:expr),*], [$($s:expr),*]) => {{
        const V: [$t; [$($v),*].len()] = [$($v),*];
        const N: usize = V.len();
        const SIGNED: bool = $t::MIN != 0;
        const M1: $t = (0 as $t).wrapping_sub(1);
        let tn = stringify!($t);
        let h = |x: $t| format!("{:#x}", x as $u);

        macro_rules! wrapping {
            ($name:expr, |$a:ident, $b:ident| $e:expr) => {{
                let t = tab2!(V, V, N, N, $t, 0, |$a, $b| $e);
                for i in 0..N { for j in 0..N {
                    println!("bin {} {tn} {} {tn} {} {tn} {}", $name, h(V[i]), h(V[j]), h(t[i][j]));
                }}
            }};
        }
        macro_rules! overflowing {
            ($name:expr, |$a:ident, $b:ident| $e:expr) => {{
                let t = tab2!(V, V, N, N, ($t, bool), (0, false), |$a, $b| $e);
                for i in 0..N { for j in 0..N {
                    println!("bin {} {tn} {} {tn} {} {tn} {} {}", $name, h(V[i]), h(V[j]), h(t[i][j].0), t[i][j].1);
                }}
            }};
        }
        macro_rules! compare {
            ($name:expr, |$a:ident, $b:ident| $e:expr) => {{
                let t = tab2!(V, V, N, N, bool, false, |$a, $b| $e);
                for i in 0..N { for j in 0..N {
                    println!("bin {} {tn} {} {tn} {} bool {}", $name, h(V[i]), h(V[j]), t[i][j]);
                }}
            }};
        }
        wrapping!("Add", |a, b| a.wrapping_add(b));
        overflowing!("AddWithOverflow", |a, b| a.overflowing_add(b));
        wrapping!("Sub", |a, b| a.wrapping_sub(b));
        overflowing!("SubWithOverflow", |a, b| a.overflowing_sub(b));
        wrapping!("Mul", |a, b| a.wrapping_mul(b));
        overflowing!("MulWithOverflow", |a, b| a.overflowing_mul(b));
        wrapping!("BitXor", |a, b| a ^ b);
        wrapping!("BitAnd", |a, b| a & b);
        wrapping!("BitOr", |a, b| a | b);
        compare!("Eq", |a, b| a == b);
        compare!("Ne", |a, b| a != b);
        compare!("Lt", |a, b| a < b);
        compare!("Le", |a, b| a <= b);
        compare!("Gt", |a, b| a > b);
        compare!("Ge", |a, b| a >= b);
        {
            let t = tab2!(V, V, N, N, i8, 0, |a, b| if a < b { -1 } else if a > b { 1 } else { 0 });
            for i in 0..N { for j in 0..N {
                println!("bin Cmp {tn} {} {tn} {} i8 {:#x}", h(V[i]), h(V[j]), t[i][j] as u8);
            }}
        }
        // Division: skip the UB cases (zero divisor, MIN / -1).
        {
            const OK: [[bool; N]; N] = tab2!(V, V, N, N, bool, false,
                |a, b| !(b == 0 || (SIGNED && a == $t::MIN && b == M1)));
            let q = tab2!(V, V, N, N, $t, 0, |a, b| if b == 0 || (SIGNED && a == $t::MIN && b == M1) { 0 } else { a / b });
            let r = tab2!(V, V, N, N, $t, 0, |a, b| if b == 0 || (SIGNED && a == $t::MIN && b == M1) { 0 } else { a % b });
            for i in 0..N { for j in 0..N {
                if OK[i][j] {
                    println!("bin Div {tn} {} {tn} {} {tn} {}", h(V[i]), h(V[j]), h(q[i][j]));
                    println!("bin Rem {tn} {} {tn} {} {tn} {}", h(V[i]), h(V[j]), h(r[i][j]));
                }
            }}
        }
        // Shifts: the MIR operator masks the amount (wrapping_shl/shr); the
        // rhs may have any integer type.
        shifts!($t, $u, V, N, u32, u32, [0, 1, 7, 8, 31, 63, 64, 127, 128, 200]);
        shifts!($t, $u, V, N, i32, u32, [-1, -8, 3, 40, -128, 129]);
        shifts!($t, $u, V, N, u8, u8, [5, 255, 16]);
        shifts!($t, $u, V, N, i128, u128, [-3, 1i128 << 100, 9]);
        // Unary.
        {
            let t = tab1!(V, N, $t, 0, |a| !a);
            for i in 0..N { println!("un Not {tn} {} {}", h(V[i]), h(t[i])); }
            if SIGNED {
                let t = tab1!(V, N, $t, 0, |a| a.wrapping_neg());
                for i in 0..N { println!("un Neg {tn} {} {}", h(V[i]), h(t[i])); }
            }
        }
        // Integer intrinsics.
        {
            let t = tab1!(V, N, u32, 0, |a| a.count_ones());
            for i in 0..N { println!("intr ctpop {tn} {} u32 {:#x}", h(V[i]), t[i]); }
            let t = tab1!(V, N, u32, 0, |a| a.leading_zeros());
            for i in 0..N { println!("intr ctlz {tn} {} u32 {:#x}", h(V[i]), t[i]); }
            let t = tab1!(V, N, u32, 0, |a| a.trailing_zeros());
            for i in 0..N { println!("intr cttz {tn} {} u32 {:#x}", h(V[i]), t[i]); }
            let t = tab1!(V, N, u32, 0, |a| if a == 0 { 0 } else { unsafe { ci::ctlz_nonzero(a) } });
            for i in 0..N { if V[i] != 0 { println!("intr ctlz_nonzero {tn} {} u32 {:#x}", h(V[i]), t[i]); } }
            let t = tab1!(V, N, u32, 0, |a| if a == 0 { 0 } else { unsafe { ci::cttz_nonzero(a) } });
            for i in 0..N { if V[i] != 0 { println!("intr cttz_nonzero {tn} {} u32 {:#x}", h(V[i]), t[i]); } }
            let t = tab1!(V, N, $t, 0, |a| a.swap_bytes());
            for i in 0..N { println!("intr bswap {tn} {} {tn} {}", h(V[i]), h(t[i])); }
            let t = tab1!(V, N, $t, 0, |a| a.reverse_bits());
            for i in 0..N { println!("intr bitreverse {tn} {} {tn} {}", h(V[i]), h(t[i])); }
            let t = tab2!(V, V, N, N, $t, 0, |a, b| ci::saturating_add(a, b));
            for i in 0..N { for j in 0..N { println!("intr saturating_add {tn} {} {} {tn} {}", h(V[i]), h(V[j]), h(t[i][j])); } }
            let t = tab2!(V, V, N, N, $t, 0, |a, b| ci::saturating_sub(a, b));
            for i in 0..N { for j in 0..N { println!("intr saturating_sub {tn} {} {} {tn} {}", h(V[i]), h(V[j]), h(t[i][j])); } }
            const S: [u32; [$($s),*].len()] = [$($s),*];
            const NS: usize = S.len();
            let t = tab2!(V, S, N, NS, $t, 0, |a, s| ci::rotate_left(a as $u, s) as $t);
            for i in 0..N { for j in 0..NS { println!("intr rotate_left {tn} {} {:#x} {tn} {}", h(V[i]), S[j], h(t[i][j])); } }
            let t = tab2!(V, S, N, NS, $t, 0, |a, s| ci::rotate_right(a as $u, s) as $t);
            for i in 0..N { for j in 0..NS { println!("intr rotate_right {tn} {} {:#x} {tn} {}", h(V[i]), S[j], h(t[i][j])); } }
            const BITS: u32 = $t::BITS;
            const B: $t = 0x5a5a5a5a5a5a5a5au64 as $t;
            let t = tab2!(V, S, N, NS, $t, 0, |a, s| if s < BITS { unsafe { ci::unchecked_funnel_shl(a as $u, B as $u, s) as $t } } else { 0 });
            for i in 0..N { for j in 0..NS { if S[j] < BITS {
                println!("intr unchecked_funnel_shl {tn} {} {} {:#x} {tn} {}", h(V[i]), h(B), S[j], h(t[i][j]));
            } } }
            let t = tab2!(V, S, N, NS, $t, 0, |a, s| if s < BITS { unsafe { ci::unchecked_funnel_shr(B as $u, a as $u, s) as $t } } else { 0 });
            for i in 0..N { for j in 0..NS { if S[j] < BITS {
                println!("intr unchecked_funnel_shr {tn} {} {} {:#x} {tn} {}", h(B), h(V[i]), S[j], h(t[i][j]));
            } } }
            // exact_div on products, which always divide evenly.
            let t = tab2!(V, V, N, N, $t, 0, |a, b| {
                let p = a.wrapping_mul(b);
                if b == 0 || (SIGNED && p == $t::MIN && b == M1) || p.wrapping_rem(b) != 0 { 0 } else { unsafe { ci::exact_div(p, b) } }
            });
            for i in 0..N { for j in 0..N {
                let (a, b) = (V[i], V[j]);
                let p = a.wrapping_mul(b);
                if !(b == 0 || (SIGNED && p == $t::MIN && b == M1) || p.wrapping_rem(b) != 0) {
                    println!("intr exact_div {tn} {} {} {tn} {}", h(p), h(b), h(t[i][j]));
                }
            } }
        }
        // Casts to every integer and float type.
        casts_from_int!($t, $u, V, N, [i8 u8, i16 u16, i32 u32, i64 u64, i128 u128, isize usize,
            u8 u8, u16 u16, u32 u32, u64 u64, u128 u128, usize usize]);
    }};
}

macro_rules! shifts {
    ($t:ident, $u:ident, $V:ident, $N:ident, $rt:ident, $ru:ident, [$($r:expr),*]) => {{
        const R: [$rt; [$($r),*].len()] = [$($r),*];
        const NR: usize = R.len();
        let tn = stringify!($t);
        let rn = stringify!($rt);
        let shl = tab2!($V, R, $N, NR, $t, 0, |a, r| a.wrapping_shl(r as u32));
        let shr = tab2!($V, R, $N, NR, $t, 0, |a, r| a.wrapping_shr(r as u32));
        for i in 0..$N { for j in 0..NR {
            println!("bin Shl {tn} {:#x} {rn} {:#x} {tn} {:#x}", $V[i] as $u, R[j] as $ru, shl[i][j] as $u);
            println!("bin Shr {tn} {:#x} {rn} {:#x} {tn} {:#x}", $V[i] as $u, R[j] as $ru, shr[i][j] as $u);
        }}
    }};
}

macro_rules! casts_from_int {
    ($t:ident, $u:ident, $V:ident, $N:ident, [$($d:ident $du:ident),*]) => {{
        let tn = stringify!($t);
        $( {
            let c = tab1!($V, $N, $d, 0, |a| a as $d);
            for i in 0..$N {
                println!("cast {tn} {:#x} {} {:#x}", $V[i] as $u, stringify!($d), c[i] as $du);
            }
        } )*
        {
            let c = tab1!($V, $N, f32, 0.0, |a| a as f32);
            for i in 0..$N { println!("cast {tn} {:#x} f32 {:#x}", $V[i] as $u, c[i].to_bits()); }
            let c = tab1!($V, $N, f64, 0.0, |a| a as f64);
            for i in 0..$N { println!("cast {tn} {:#x} f64 {:#x}", $V[i] as $u, c[i].to_bits()); }
            let c = tab1!($V, $N, f16, 0.0, |a| a as f16);
            for i in 0..$N { println!("cast {tn} {:#x} f16 {:#x}", $V[i] as $u, c[i].to_bits()); }
            let c = tab1!($V, $N, f128, 0.0, |a| a as f128);
            for i in 0..$N { println!("cast {tn} {:#x} f128 {:#x}", $V[i] as $u, c[i].to_bits()); }
        }
    }};
}

macro_rules! float_section {
    ($t:ident, $u:ident, [$($v:expr),*], [$($w:expr),*], [$($fm:expr),*]) => {{
        const FM: [$t; [$($fm),*].len()] = [$($fm),*];
        const NF: usize = FM.len();
        const V: [$t; [$($v),*].len()] = [$($v),*];
        const N: usize = V.len();
        const W: [$t; [$($w),*].len()] = [$($w),*];
        const NW: usize = W.len();
        let tn = stringify!($t);
        let h = |x: $t| format!("{:#x}", x.to_bits());
        macro_rules! arith {
            ($name:expr, |$a:ident, $b:ident| $e:expr) => {{
                let t = tab2!(V, V, N, N, $t, 0.0, |$a, $b| $e);
                for i in 0..N { for j in 0..N {
                    println!("bin {} {tn} {} {tn} {} {tn} {}", $name, h(V[i]), h(V[j]), h(t[i][j]));
                }}
            }};
        }
        macro_rules! compare {
            ($name:expr, |$a:ident, $b:ident| $e:expr) => {{
                let t = tab2!(V, V, N, N, bool, false, |$a, $b| $e);
                for i in 0..N { for j in 0..N {
                    println!("bin {} {tn} {} {tn} {} bool {}", $name, h(V[i]), h(V[j]), t[i][j]);
                }}
            }};
        }
        macro_rules! intr2 {
            ($name:expr, |$a:ident, $b:ident| $e:expr) => {{
                let t = tab2!(V, V, N, N, $t, 0.0, |$a, $b| $e);
                for i in 0..N { for j in 0..N {
                    println!("intr {} {tn} {} {} {tn} {}", $name, h(V[i]), h(V[j]), h(t[i][j]));
                }}
            }};
        }
        macro_rules! intr1 {
            ($name:expr, |$a:ident| $e:expr) => {{
                let t = tab1!(W, NW, $t, 0.0, |$a| $e);
                for i in 0..NW { println!("intr {} {tn} {} {tn} {}", $name, h(W[i]), h(t[i])); }
            }};
        }
        arith!("Add", |a, b| a + b);
        arith!("Sub", |a, b| a - b);
        arith!("Mul", |a, b| a * b);
        arith!("Div", |a, b| a / b);
        arith!("Rem", |a, b| a % b);
        compare!("Eq", |a, b| a == b);
        compare!("Ne", |a, b| a != b);
        compare!("Lt", |a, b| a < b);
        compare!("Le", |a, b| a <= b);
        compare!("Gt", |a, b| a > b);
        compare!("Ge", |a, b| a >= b);
        {
            let t = tab1!(V, N, $t, 0.0, |a| -a);
            for i in 0..N { println!("un Neg {tn} {} {}", h(V[i]), h(t[i])); }
        }
        intr1!("floor", |a| ci::floor(a));
        intr1!("ceil", |a| ci::ceil(a));
        intr1!("trunc", |a| ci::trunc(a));
        intr1!("round", |a| ci::round(a));
        intr1!("round_ties_even", |a| ci::round_ties_even(a));
        intr1!("fabs", |a| ci::fabs(a));
        float_minmax!($t, intr2);
        intr2!("fadd_algebraic", |a, b| ci::fadd_algebraic(a, b));
        intr2!("fsub_algebraic", |a, b| ci::fsub_algebraic(a, b));
        intr2!("fmul_algebraic", |a, b| ci::fmul_algebraic(a, b));
        intr2!("fdiv_algebraic", |a, b| ci::fdiv_algebraic(a, b));
        intr2!("frem_algebraic", |a, b| ci::frem_algebraic(a, b));
        {
            // fma / fmuladd over (a, b, c) triples from W.
            const F: [[[($t, $t); NF]; NF]; NF] = {
                let mut o = [[[(0.0, 0.0); NF]; NF]; NF];
                let mut i = 0;
                while i < NF {
                    let mut j = 0;
                    while j < NF {
                        let mut k = 0;
                        while k < NF {
                            o[i][j][k] = (ci::fma(FM[i], FM[j], FM[k]), ci::fmuladd(FM[i], FM[j], FM[k]));
                            k += 1;
                        }
                        j += 1;
                    }
                    i += 1;
                }
                o
            };
            for i in 0..NF { for j in 0..NF { for k in 0..NF {
                println!("intr fma {tn} {} {} {} {tn} {}", h(FM[i]), h(FM[j]), h(FM[k]), h(F[i][j][k].0));
                println!("intr fmuladd {tn} {} {} {} {tn} {}", h(FM[i]), h(FM[j]), h(FM[k]), h(F[i][j][k].1));
            }}}
        }
        // Casts from W to every integer type and both float types.
        casts_from_float!($t, W, NW, [i8 u8, i16 u16, i32 u32, i64 u64, i128 u128, isize usize,
            u8 u8, u16 u16, u32 u32, u64 u64, u128 u128, usize usize]);
    }};
}

macro_rules! float_minmax {
    (f16, $intr2:ident) => { float_minmax_more!(f16, $intr2); };
    (f128, $intr2:ident) => { float_minmax_more!(f128, $intr2); };
    (f32, $intr2:ident) => {
        $intr2!("copysign", |a, b| ci::copysignf32(a, b));
        $intr2!("minimum", |a, b| ci::minimumf32(a, b));
        $intr2!("maximum", |a, b| ci::maximumf32(a, b));
        $intr2!("minimum_number_nsz", |a, b| ci::minimum_number_nsz_f32(a, b));
        $intr2!("maximum_number_nsz", |a, b| ci::maximum_number_nsz_f32(a, b));
    };
    (f64, $intr2:ident) => {
        $intr2!("copysign", |a, b| ci::copysignf64(a, b));
        $intr2!("minimum", |a, b| ci::minimumf64(a, b));
        $intr2!("maximum", |a, b| ci::maximumf64(a, b));
        $intr2!("minimum_number_nsz", |a, b| ci::minimum_number_nsz_f64(a, b));
        $intr2!("maximum_number_nsz", |a, b| ci::maximum_number_nsz_f64(a, b));
    };
}

macro_rules! float_minmax_more {
    (f16, $intr2:ident) => {
        $intr2!("copysign", |a, b| ci::copysignf16(a, b));
        $intr2!("minimum", |a, b| ci::minimumf16(a, b));
        $intr2!("maximum", |a, b| ci::maximumf16(a, b));
        $intr2!("minimum_number_nsz", |a, b| ci::minimum_number_nsz_f16(a, b));
        $intr2!("maximum_number_nsz", |a, b| ci::maximum_number_nsz_f16(a, b));
    };
    (f128, $intr2:ident) => {
        $intr2!("copysign", |a, b| ci::copysignf128(a, b));
        $intr2!("minimum", |a, b| ci::minimumf128(a, b));
        $intr2!("maximum", |a, b| ci::maximumf128(a, b));
        $intr2!("minimum_number_nsz", |a, b| ci::minimum_number_nsz_f128(a, b));
        $intr2!("maximum_number_nsz", |a, b| ci::maximum_number_nsz_f128(a, b));
    };
}

macro_rules! casts_from_float {
    ($t:ident, $V:ident, $N:ident, [$($d:ident $du:ident),*]) => {{
        let tn = stringify!($t);
        $( {
            let c = tab1!($V, $N, $d, 0, |a| a as $d);
            for i in 0..$N {
                println!("cast {tn} {:#x} {} {:#x}", $V[i].to_bits(), stringify!($d), c[i] as $du);
            }
        } )*
        {
            let c = tab1!($V, $N, f32, 0.0, |a| a as f32);
            for i in 0..$N { println!("cast {tn} {:#x} f32 {:#x}", $V[i].to_bits(), c[i].to_bits()); }
            let c = tab1!($V, $N, f64, 0.0, |a| a as f64);
            for i in 0..$N { println!("cast {tn} {:#x} f64 {:#x}", $V[i].to_bits(), c[i].to_bits()); }
            let c = tab1!($V, $N, f16, 0.0, |a| a as f16);
            for i in 0..$N { println!("cast {tn} {:#x} f16 {:#x}", $V[i].to_bits(), c[i].to_bits()); }
            let c = tab1!($V, $N, f128, 0.0, |a| a as f128);
            for i in 0..$N { println!("cast {tn} {:#x} f128 {:#x}", $V[i].to_bits(), c[i].to_bits()); }
        }
    }};
}

fn main() {
    println!("# Generated by numeric_gen.rs with rustc's const evaluator; do not edit.");
    println!("# intr: rotate_*/funnel shift amounts are u32 bits; float intrinsic names omit the type suffix.");
    int_section!(i8, u8, [i8::MIN, -7, -1, 0, 1, 3, i8::MAX], [0, 1, 3, 7, 8, 9, 100]);
    int_section!(u8, u8, [0, 1, 3, 7, 0x80, u8::MAX - 1, u8::MAX], [0, 1, 5, 8, 15]);
    int_section!(i16, u16, [i16::MIN, -300, -1, 0, 1, 255, i16::MAX], [0, 3, 15, 16, 17]);
    int_section!(u16, u16, [0, 1, 255, 0x8000, 0xbeef, u16::MAX], [0, 4, 16, 33]);
    int_section!(i32, u32, [i32::MIN, -65536, -1, 0, 1, 46341, i32::MAX], [0, 1, 31, 32, 45]);
    int_section!(u32, u32, [0, 1, 3, 0x8000_0000, 0xdead_beef, u32::MAX], [0, 13, 32, 64]);
    int_section!(i64, u64, [i64::MIN, -3037000500, -1, 0, 1, 3037000500, i64::MAX], [0, 1, 63, 64, 70]);
    int_section!(u64, u64, [0, 1, 1 << 53 | 1, 0x8000_0000_0000_0000, 0x0123_4567_89ab_cdef, u64::MAX], [0, 7, 64, 99]);
    int_section!(i128, u128, [i128::MIN, -(1 << 64), -1, 0, 1, 1 << 100, (1 << 64) + 1, i128::MAX], [0, 1, 64, 127, 128, 200]);
    int_section!(u128, u128, [0, 1, 1 << 64, (1 << 127) + 1, u128::MAX - 1, u128::MAX, 0x0123_4567_89ab_cdef_fedc_ba98_7654_3210], [0, 5, 64, 128, 129]);
    int_section!(isize, usize, [isize::MIN, -2, -1, 0, 1, isize::MAX], [0, 1, 64, 65]);
    int_section!(usize, usize, [0, 1, 2, 1 << 63, usize::MAX], [0, 1, 63]);
    // Extra int-to-float rounding cases (ties, near 2^127 / 2^128).
    {
        const V: [u128; 14] = [
            (1 << 24) + 1, (1 << 24) + 3, (1 << 53) + 1, (1 << 53) + 3, (1 << 64) - 1,
            (1 << 104) + (1 << 80), (1 << 104) + (1 << 80) + 1, (1 << 127) - 1, 1 << 127,
            u128::MAX, u128::MAX - (1 << 103), u128::MAX - (1 << 104) + 1, 0xffff_ff7f_ffff_ffff_ffff_ffff_ffff_ffff, 0x0000_0000_0000_0001_0000_0000_0000_0001,
        ];
        const N: usize = V.len();
        let f = tab1!(V, N, f32, 0.0, |a| a as f32);
        let d = tab1!(V, N, f64, 0.0, |a| a as f64);
        let fi = tab1!(V, N, f32, 0.0, |a| (a as i128) as f32);
        let di = tab1!(V, N, f64, 0.0, |a| (a as i128) as f64);
        let fl = tab1!(V, N, f32, 0.0, |a| (a as u64) as f32);
        let fli = tab1!(V, N, f32, 0.0, |a| (a as i64) as f32);
        let dl = tab1!(V, N, f64, 0.0, |a| (a as u64) as f64);
        for i in 0..N {
            println!("cast u128 {:#x} f32 {:#x}", V[i], f[i].to_bits());
            println!("cast u128 {:#x} f64 {:#x}", V[i], d[i].to_bits());
            println!("cast i128 {:#x} f32 {:#x}", V[i], fi[i].to_bits());
            println!("cast i128 {:#x} f64 {:#x}", V[i], di[i].to_bits());
            println!("cast u64 {:#x} f32 {:#x}", V[i] as u64, fl[i].to_bits());
            println!("cast i64 {:#x} f32 {:#x}", V[i] as u64, fli[i].to_bits());
            println!("cast u64 {:#x} f64 {:#x}", V[i] as u64, dl[i].to_bits());
        }
    }
    float_section!(f32, u32,
        [0.0, -0.0, 1.0, -1.5, 0.1, 3.0, f32::MAX, f32::MIN_POSITIVE, 1e-45, -1e-45, f32::INFINITY, f32::NEG_INFINITY, f32::NAN, 16777216.0],
        [0.0, -0.0, 0.5, -0.5, 1.5, 2.5, -2.5, 0.49999997, 300.7, -129.9, 255.9, 1e10, 3.4e38, -3.4e38,
         1.7014118e38, 2147483648.0, f32::INFINITY, f32::NEG_INFINITY, f32::NAN, f32::from_bits(0xffc00000), f32::from_bits(0x7f800001), 1e-45, 1.0000001, 8388609.0],
        [1.0000001, -1.0000001, 16777216.0, 1e-45, -0.0, 3.4e38, f32::INFINITY, f32::NAN, 0.1]);
    float_section!(f64, u64,
        [0.0, -0.0, 1.0, -1.5, 0.1, 3.0, f64::MAX, f64::MIN_POSITIVE, 5e-324, -5e-324, f64::INFINITY, f64::NEG_INFINITY, f64::NAN, 9007199254740992.0, 1e300],
        [0.0, -0.0, 0.5, -0.5, 2.5, -2.5, 0.49999999999999994, 4503599627370497.0, 300.7, -129.0, -128.9, 65535.5, 1e19, 1.8446744073709552e19,
         9.223372036854776e18, -9.223372036854776e18, 1.7014118346046923e38, 3.402823669209385e38, 3.4028236692093846e38, 1e40, -1e40,
         1.0000000596046448, 1.0000000596046450, 1.401298464324817e-45, 7.006492321624085e-46, 1e-320,
         f64::INFINITY, f64::NEG_INFINITY, f64::NAN, f64::from_bits(0xfff8000000000000), f64::from_bits(0x7ff0000000000001), f64::from_bits(0x7ff8000000000123)],
        [1.0000000000000002, -1.0000000000000002, 9007199254740992.0, 5e-324, -0.0, 1e308, f64::INFINITY, f64::NAN, 0.1]);
    float_section!(f16, u16,
        [0.0, -0.0, 1.0, -1.5, 0.1, 3.0, f16::MAX, f16::MIN_POSITIVE, f16::from_bits(1), f16::from_bits(0x8001), f16::INFINITY, f16::NEG_INFINITY, f16::NAN, 2048.0, 1000.0],
        [0.0, -0.0, 0.5, -0.5, 1.5, 2.5, -2.5, 0.4998, 300.7, -129.9, 255.9, 65504.0, -65504.0, 1024.5, 2047.5,
         f16::INFINITY, f16::NEG_INFINITY, f16::NAN, f16::from_bits(0xfe00), f16::from_bits(0x7c01), f16::from_bits(1), 1.001, 0.00006103515625, -0.00003],
        [1.001, -1.001, 2048.0, f16::from_bits(1), -0.0, 65504.0, f16::INFINITY, f16::NAN, 0.1, 0.00006103515625]);
    float_section!(f128, u128,
        [0.0, -0.0, 1.0, -1.5, 0.1, 3.0, f128::MAX, f128::MIN_POSITIVE, f128::from_bits(1), f128::from_bits(1 << 127 | 1), f128::INFINITY, f128::NEG_INFINITY, f128::NAN,
         10384593717069655257060992658440192.0, 1e300, 1e4000, 1e-4000],
        [0.0, -0.0, 0.5, -0.5, 2.5, -2.5, 0.49999999999999999999999999999999998, 1.7014118346046923173168730371588411e38, -1.7014118346046923173168730371588411e38,
         3.4028236692093846346337460743176821e38, 3.4028236692093846346337460743176822e38, 1.8446744073709551616e19, 9.223372036854775807e18, 9.2233720368547758075e18,
         1e40, -1e40, 300.7, -129.9, 65504.0, 65520.0, 65519.99, 3.4028235677973366e38, 3.4028235677973367e38, 1e-4940, 5.96e-8, 2.98e-8, 2.9802322387695312e-8,
         f128::INFINITY, f128::NEG_INFINITY, f128::NAN, f128::from_bits(0x7fff0000000000000000000000000001), 1.0000000000000000000000000000000002, 1.0000000000000002220446049250313081],
        [1.0000000000000000000000000000000002, -1.0000000000000000000000000000000002, 10384593717069655257060992658440192.0, f128::from_bits(1), -0.0, 1e4932,
         f128::INFINITY, f128::NAN, 0.1, f128::MIN_POSITIVE]);
}
