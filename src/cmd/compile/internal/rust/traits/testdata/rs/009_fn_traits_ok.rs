#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

struct NC;
fn plus(x: u8) -> u8 { loop {} }
fn need_fn<F: Fn(u8) -> u16>(f: F) { loop {} }

mod check_0 {
    use super::*;
    fn c() { need_fn(|x: u8| x as u16); }
}
mod check_1 {
    use super::*;
    fn c() { need_fn(|x: u8| x as u16); }
}
mod check_3 {
    use super::*;
    fn need<F: FnMut(u8) -> u16>(_: F) {} fn c() { let mut n = 0u16; need(move |x: u8| { n += x as u16; n }); }
}
mod check_5 {
    use super::*;
    fn need<F: FnOnce(u8) -> u16>(_: F) {} fn c() { let s = NC; need(move |x: u8| { drop(s); 0 }); }
}
mod check_6 {
    use super::*;
    fn out<F: FnOnce(u8) -> R, R>(f: F) -> R { f(0) } fn c() { let _: u16 = out(|x: u8| x as u16); }
}
mod check_7 {
    use super::*;
    fn need<F: Fn(u8) -> u8>(_: F) {} fn c() { need(plus); }
}
mod check_8 {
    use super::*;
    fn out<F: FnOnce(u8) -> R, R>(f: F) -> R { f(0) } fn c() { let _: u8 = out(plus); }
}
mod check_9 {
    use super::*;
    fn need<F: Fn(u8) -> u8>(_: F) {} fn c(f: fn(u8) -> u8) { need(f); }
}
mod check_11 {
    use super::*;
    fn need<F: Fn(u8) -> u8>(_: F) {} fn c(f: extern "C" fn(u8) -> u8) { need(f); }
}
mod check_13 {
    use super::*;
    fn c() { let f = |x: u8| x as u16; need_fn(&f); }
}
mod check_14 {
    use super::*;
    fn out<F: FnOnce(u8) -> R, R>(f: F) -> R { f(0) } fn c() { let f = |x: u8| x as u16; let _: u16 = out(&f); }
}
mod check_15 {
    use super::*;
    fn c(b: Box<dyn Fn(u8) -> u16>) { need_fn(b); }
}
mod check_16 {
    use super::*;
    fn out<F: FnOnce(u8) -> R, R>(f: F) -> R { f(0) } fn c(b: Box<dyn Fn(u8) -> u16>) { let _: u16 = out(b); }
}
mod check_17 {
    use super::*;
    fn need<F: FnMut(u8) -> u16 + ?Sized>() {} fn c() { need::<dyn Fn(u8) -> u16>(); }
}
mod check_18 {
    use super::*;
    fn need<T: Copy>(_: T) {} fn c() { let x = 1u8; need(move || x); }
}
