#![crate_type = "lib"]
#![no_std]
#![feature(core_intrinsics)]
#![allow(internal_features, unused)]
use core::intrinsics::transmute;
#[inline(never)] pub fn opaque<T>(x: T) -> T { x }
pub union U { pub a: u32, pub b: f32 }
pub struct W(pub u32);

pub fn g2_freeze_ref(r: &(u32, u32)) -> u32 { let a = r.0; opaque(a); let b = r.0; let c = (*r).1; a + b + c }
pub fn g2_option(x: u32) -> u32 { let o = Some(x); match o { Some(y) => y, None => 0 } }
pub fn g2_discr() -> isize { let o: Option<u8> = Some(3); unsafe { core::intrinsics::discriminant_value(&o) as isize } }
pub fn g2_union(x: u32) -> u32 { let u = U { a: x }; unsafe { u.a } }
pub fn g2_transmute(x: u32) -> u32 { let w = W(x); let y: u32 = unsafe { transmute(w) }; y }
pub fn g2_transmute2(x: u32) -> i32 { let a: i32 = unsafe { transmute(x) }; let b: u32 = unsafe { transmute(a) }; let c: i32 = unsafe { transmute(b) }; c }
pub fn g2_repeat(x: u8) -> [u8; 8] { [x, x, x, x, x, x, x, x] }
pub fn g2_ptr_cmp(p: *const u32, q: *const u32) -> bool { (p as *const u8) == (q as *const u8) }
pub fn g2_neg(x: i32) -> i32 { let a = -x; let b = -a; b }
pub fn g2_not_eq(x: u32, y: u32) -> bool { let a = x == y; !a }
pub fn g2_tuple(x: u32) -> (u32, u32) { let t = (x, 5); let u = (t.0, t.1); u }
pub fn g2_index(a: [u32; 4]) -> u32 { let i = 2; a[i] }
pub fn g2_array_copy(a: &[u32; 4]) -> u32 { let b = *a; b[1] + a[1] }
pub fn g2_wide(s: &str) -> usize { let p = s as *const str; let q = p as *const [u8]; unsafe { (&*q).len() } }
pub fn g2_char() -> u32 { let c = 'a'; c as u32 + 1 }
pub fn g2_signed() -> i8 { let a: i8 = -100; let b = a.wrapping_sub(100); b }
pub fn g2_div(x: u32) -> u32 { x / 1 + x * 0 + (x | 0) }
