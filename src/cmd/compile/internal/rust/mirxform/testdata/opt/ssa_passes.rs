#![crate_type = "lib"]
#![no_std]
#![feature(core_intrinsics)]
#![allow(internal_features, unused)]

pub struct P { pub a: u32, pub b: u32 }
pub struct Q { pub p: P, pub c: u64 }
pub enum E { A(u32), B(u8, u8), C }

#[inline(never)] pub fn opaque<T>(x: T) -> T { x }
#[inline(never)] pub fn sink(_: u32) {}

// CopyProp
pub fn cp_chain(x: u32) -> u32 { let y = x; let z = y; opaque(z); let w = z; w }
pub fn cp_struct(p: P) -> P { let q = p; let r = q; opaque(r) }
pub fn cp_ret(x: u32) -> u32 { let y = opaque(x); let z = y; z }

// ReferencePropagation
pub fn rp_deref(x: u32) -> u32 { let r = &x; let s = &*r; *s + *r }
pub fn rp_mut(mut x: u32) -> u32 { let r = &mut x; *r += 1; let s = &mut *r; *s += 2; x }
pub fn rp_field(q: &Q) -> u64 { let p = &q.p; let a = &p.a; (*a as u64) + q.c }
pub fn rp_ptr(x: &mut [u32; 4]) -> u32 { let p = x as *mut [u32; 4]; unsafe { (*p)[1] + (*p)[2] } }

// SingleUseConsts
pub const K: u32 = 7;
pub fn suc_if(x: u32) -> u32 { if K > 3 { x + K } else { x } }
pub fn suc_match(x: u32) -> u32 { match K { 7 => x, _ => 0 } }

// SROA
pub fn sroa_tuple(a: u32, b: u64) -> u64 { let t = (a, b); let u = t; (u.0 as u64) + u.1 }
pub fn sroa_struct(a: u32, b: u32) -> u32 { let p = P { a, b }; let q = Q { p, c: 3 }; q.p.a + q.p.b + q.c as u32 }
pub fn sroa_const() -> u32 { let p = P { a: 1, b: 2 }; opaque(p.a) + p.b }
pub fn sroa_escape(a: u32) -> u32 { let p = P { a, b: a }; let r = &p; r.a + p.b }

// DSE
pub fn dse_simple(mut x: u32) -> u32 { x = 5; x = opaque(x); x = 7; let _y = x; opaque(3) }
pub fn dse_blocks(c: bool, x: u32) -> u32 { let mut y = x; if c { y = 1; } else { y = 2; } y = opaque(x); y }
pub fn dse_call(p: P) -> P { let q = p; opaque(q) }

// GVN
pub fn gvn_repeat(x: u32, y: u32) -> u32 { let a = x + y; let b = x + y; opaque(a); a * b }
pub fn gvn_consts() -> u32 { let a = 3u32; let b = a * 4 + 1; let c = b << 2; c ^ 1 }
pub fn gvn_overflow(x: u8) -> (u8, bool) { let a = x.overflowing_add(0); let b = 200u8.overflowing_add(100); (a.0 + b.0, a.1 | b.1) }
pub fn gvn_enum(x: u32) -> u32 { let e = E::A(x); match e { E::A(y) => y, E::B(a, b) => (a + b) as u32, E::C => 0 } }
pub fn gvn_deref(r: &u32) -> u32 { let a = *r; opaque(a); let b = *r; a + b }
pub fn gvn_slice(s: &[u8]) -> usize { let a = s.len(); let b = s.len(); a + b }
pub fn gvn_array() -> [u32; 6] { [1, 1, 1, 1, 1, 1] }
pub fn gvn_casts(x: u8) -> u64 { let a = x as u32; let b = a as u64; let c = 300i32 as u8; b + c as u64 }
pub fn gvn_str() -> u8 { let s = b"abc"; s[1] }
pub fn gvn_aggr(p: P) -> P { let a = p.a; let b = p.b; P { a, b } }
pub fn gvn_cmp(x: u32) -> bool { let a = x == x; let b = x - x; let c = x & 0; a && b == c }
pub fn gvn_ptrmeta(s: &[u8; 4]) -> usize { let t: &[u8] = s; t.len() }
pub fn gvn_bool(x: bool) -> bool { !(!x) }
pub fn gvn_float(x: f64) -> f64 { let a = 1.5f64 * 2.0; x + a }

// SsaRangePropagation
pub fn srp_if(x: u32) -> u32 { let b = x < 9; if b { let c = b; if c { 1 } else { 2 } } else { 3 } }
pub fn srp_switch(x: u8) -> u8 { match x { 3 => x + 1, 5 => x * 2, _ => 0 } }
pub fn srp_assume(x: bool) -> bool { unsafe { core::intrinsics::assume(x) }; x }
