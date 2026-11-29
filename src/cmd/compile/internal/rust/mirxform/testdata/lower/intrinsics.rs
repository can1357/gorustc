#![feature(core_intrinsics, contracts)]
#![allow(internal_features, incomplete_features)]
use std::intrinsics;

pub fn arith(a: i32, b: i32) -> i32 {
    let x = intrinsics::wrapping_add(a, b);
    let y = intrinsics::wrapping_sub(x, b);
    let z = intrinsics::wrapping_mul(y, a);
    unsafe {
        let p = intrinsics::unchecked_add(z, 1);
        let q = intrinsics::unchecked_sub(p, a);
        let r = intrinsics::unchecked_mul(q, b);
        let s = intrinsics::unchecked_div(r, a);
        let t = intrinsics::unchecked_rem(s, b);
        let u = intrinsics::unchecked_shl(t, 3u32);
        intrinsics::unchecked_shr(u, 2u32)
    }
}

pub fn cmp(a: u8, b: u8) -> std::cmp::Ordering {
    intrinsics::three_way_compare(a, b)
}

pub fn overflow(a: u64, b: u64) -> (u64, bool) {
    let (x, _) = intrinsics::add_with_overflow(a, b);
    let (y, _) = intrinsics::sub_with_overflow(x, b);
    intrinsics::mul_with_overflow(y, a)
}

pub fn misc(b: bool, v: Vec<u8>) {
    unsafe { intrinsics::assume(b) };
    intrinsics::forget(v);
}

pub fn never() -> ! {
    unsafe { intrinsics::unreachable() }
}

pub fn checks() -> (bool, bool) {
    (intrinsics::ub_checks(), intrinsics::overflow_checks())
}

pub enum E { A(u8), B, C }

pub fn reads(p: *const u32, e: &E) -> (u32, isize) {
    let x = unsafe { intrinsics::read_via_copy(p) };
    let d = intrinsics::discriminant_value(e);
    (x, d)
}

pub fn ptrs(p: *const u8, n: usize, s: *const [u16]) -> (*const u8, usize) {
    let q = unsafe { intrinsics::offset(p, n) };
    let m = intrinsics::ptr_metadata(s);
    (q, m)
}

pub fn aggregate(p: *const u16, n: usize) -> *const [u16] {
    intrinsics::aggregate_raw_ptr(p, n)
}

pub fn transmutes(a: u32, b: [u8; 4]) -> (f32, u32) {
    let x: f32 = unsafe { intrinsics::transmute(a) };
    let y: u32 = unsafe { intrinsics::transmute_unchecked(b) };
    (x, y)
}

pub fn get(s: &[u32], i: usize, m: &mut [u32], r: *const [u32], w: *mut [u32]) -> u32 {
    let a: &u32 = unsafe { intrinsics::slice_get_unchecked(s, i) };
    let b: &mut u32 = unsafe { intrinsics::slice_get_unchecked(m, i) };
    let c: *const u32 = unsafe { intrinsics::slice_get_unchecked(r, i) };
    let d: *mut u32 = unsafe { intrinsics::slice_get_unchecked(w, i) };
    *a + *b + unsafe { *c + *d }
}

pub fn copy(src: *const u64, dst: *mut u64, n: usize) {
    unsafe { intrinsics::copy_nonoverlapping(src, dst, n) }
}
