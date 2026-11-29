#![allow(dead_code)]
#[inline]
fn a() {}
#[inline(always)]
fn b() {}
#[inline(never)]
#[cold]
fn c() {}
#[must_use]
fn d() -> i32 { 1 }
#[must_use = "reason"]
fn e() -> i32 { 1 }
#[track_caller]
fn g() {}
#[unsafe(no_mangle)]
pub extern "C" fn h() {}
#[repr(C)]
struct S { a: u8 }
#[repr(u8)]
enum E { A }
#[repr(C, packed(2))]
struct P(u8);
#[repr(transparent)]
struct T(u8);
#[repr(align(16))]
struct Al(u8);
#[non_exhaustive]
pub struct NE;
#[allow(unused_variables, clippy::all)]
fn i() {}
#[deny(warnings)]
#[warn(missing_docs)]
fn j() {}
