#![crate_type = "lib"]
#![feature(core_intrinsics, rustc_attrs)]
#![allow(internal_features)]

pub enum E { A, B, C }
pub enum Void {}
pub enum WV { A(i32), B(Void), C }
#[derive(Clone, Copy)]
pub enum F { X, Y(u8), Z }
pub enum O2<T> { Some(T), None, Other }

extern "Rust" {
    fn f1() -> i32;
    fn f2() -> i32;
    fn f3() -> i32;
}

pub fn ueb_otherwise(e: E) -> i32 { match e { E::A => 1, E::B => 2, _ => unsafe { f3() } } }
pub fn ueb_void(e: WV) -> i32 { match e { WV::A(x) => x, WV::B(_) => 5, WV::C => unsafe { f1() } } }

pub fn up(x: u8, v: Option<Void>) -> i32 {
    match x {
        0 => unsafe { f1() },
        1 => match v { Some(n) => match n {}, None => unsafe { f2() } },
        2 => match v { Some(n) => match n {}, None => unsafe { f3() } },
        _ => 4,
    }
}

pub fn mb_eq(x: u8) -> bool { match x { 42 => true, _ => false } }
pub fn mb_int(e: E) -> i16 { match e { E::A => 0, E::B => 1, E::C => 2 } }
pub fn mb_copy(f: &F) -> F { match *f { F::X => F::X, F::Y(v) => F::Y(v), F::Z => F::Z } }
pub fn mb_some(bar: Option<()>) -> bool { match bar { Some(_) => true, None => false } }
pub fn mb_tuple(i: i32) -> (bool, bool) { match i { 7 => (false, true), _ => (true, true) } }

pub fn eob(x: O2<u32>, y: O2<bool>) -> u32 {
    match (x, y) { (O2::Some(_), O2::Some(_)) => 0, (O2::None, O2::None) => 2, (O2::Other, O2::Other) => 3, _ => 1 }
}
pub fn eob2(x: Option<u32>, y: Option<u32>) -> u32 { match (x, y) { (Some(a), Some(b)) => a + b, _ => 1 } }

pub fn sci(x: i32) -> i32 { if x == 42 { unsafe { f1() } } else { unsafe { f2() } } }
pub fn sci_ne(x: char) -> i32 { if x != 'a' { unsafe { f1() } } else { unsafe { f2() } } }

const C: bool = false;
pub fn scc(x: i32) -> i32 { if C { unsafe { f1() } } else { x } }
pub fn scc_assume(x: i32) -> i32 { unsafe { core::intrinsics::assume(true) }; if x > 0 { unsafe { core::intrinsics::assume(1 + 1 == 3) }; 7 } else { x } }

pub fn is_bool(x: bool, y: bool) -> (bool, bool, bool) { (x == true, false != y, x == false) }
pub fn is_refderef(x: &i32) -> &i32 { &*x }
pub fn is_cast(x: u32, y: i32) -> (u32, u32) { (x as u32, unsafe { core::intrinsics::transmute::<i32, u32>(y) }) }
pub fn is_repeat(x: u8) -> [u8; 1] { [x; 1] }
pub fn is_agg() -> [i32; 5] { [7, 7, 7, 7, 7] }
pub fn is_clone(x: &u32) -> u32 { x.clone() }
pub fn is_sov(p: &[u16], q: &u64) -> (usize, usize, usize) { unsafe { (core::intrinsics::size_of_val(q), core::intrinsics::align_of_val(p), core::intrinsics::size_of_val(p)) } }
pub fn is_raweq(a: &[u8; 4], b: &[u8; 4]) -> bool { unsafe { core::intrinsics::raw_eq(a, b) } }
pub fn is_ub() -> bool { core::intrinsics::ub_checks() }
pub fn is_assert() { core::intrinsics::assert_inhabited::<u32>(); core::intrinsics::assert_zero_valid::<&u8>(); }
pub fn is_sw(x: u8) -> i32 { match x { 0 => 1, 1 => 1, 2 => unsafe { f1() }, _ => 1 } }

pub unsafe fn ca(p: *const u32, q: *mut [u16; 3], r: *const u8) -> u32 { (*q)[1] = 4; let _s = &(*q)[2]; *p + *r as u32 }
pub fn ce(x: u8) -> E { unsafe { core::mem::transmute::<u8, E>(x) } }
pub enum N2 { A(u32, bool), B }
pub fn ce_niche(x: usize) -> Option<&'static u8> { unsafe { core::mem::transmute::<usize, Option<&'static u8>>(x) } }
pub fn ce_niche2(x: u64) -> N2 { unsafe { core::mem::transmute::<u64, N2>(x) } }
pub fn ce_void(x: ()) -> Void { unsafe { core::mem::transmute::<(), Void>(x) } }

pub fn mb_copy3(f: &F) -> F { match *f { F::X => F::X, F::Y(..) => *f, F::Z => F::Z } }
pub fn mb_u8_i8(x: u8) -> i8 { match x { 0 => 0, 127 => 127, 128 => -128, 255 => -1, _ => unsafe { core::hint::unreachable_unchecked() } } }
pub fn mb_u8_u16(x: u8) -> u16 { match x { 0 => 0, 1 => 1, 200 => 200, _ => unsafe { core::hint::unreachable_unchecked() } } }
#[rustc_nounwind]
#[inline(never)]
pub fn nw() -> i32 { 3 }
pub fn is_nounwind() -> i32 { nw() }
pub fn is_ptragg(p: *const u8) -> *const u8 { core::intrinsics::aggregate_raw_ptr::<*const u8, *const u8, ()>(p, ()) }
