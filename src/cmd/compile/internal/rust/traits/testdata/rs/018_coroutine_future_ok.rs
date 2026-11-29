#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

fn need_future<F: Future<Output = u32>>(f: F) { loop {} }

mod check_0 {
    use super::*;
    async fn f() -> u32 { 0 } fn c() { need_future(f()); }
}
mod check_1 {
    use super::*;
    async fn f() -> u32 { 0 } fn c() { need_future(f()); }
}
mod check_4 {
    use super::*;
    async fn f() -> u32 { 0 } fn need<I: Send>(_: I) {} fn c() { need(f()); }
}
mod check_5 {
    use super::*;
    async fn f() -> u32 { 0 } fn need<I: Sync>(_: I) {} fn c() { need(f()); }
}
mod check_7 {
    use super::*;
    async fn f() -> u32 { 0 } fn need<I: Sized>(_: I) {} fn c() { need(f()); }
}
