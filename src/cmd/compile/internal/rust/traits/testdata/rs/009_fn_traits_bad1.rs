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

mod check {
    use super::*;
    fn need<F: FnMut(u8) -> u16>(_: F) {} fn c() { let s = NC; let f = move |x: u8| { drop(s); 0 }; need(f); }
}
