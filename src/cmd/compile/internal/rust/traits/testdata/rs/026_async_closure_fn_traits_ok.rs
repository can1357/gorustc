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
fn once<F: FnOnce() -> T, T>(f: F) -> T { loop {} }
fn need_fn<F: Fn() -> T, T>(f: F) { loop {} }
fn need_fn_mut<F: FnMut() -> T, T>(f: F) { loop {} }

mod check_0 {
    use super::*;
    fn c() { let c = async || {}; let _f = once(c); }
}
mod check_1 {
    use super::*;
    fn c() { let c = async || {}; need_fn(c); }
}
mod check_2 {
    use super::*;
    fn c(x: &u8) { let c = async || { *x }; need_fn_mut(c); }
}
mod check_3 {
    use super::*;
    fn c() { let s = NC; let c = async move || { drop(s); }; let _f = once(c); }
}
