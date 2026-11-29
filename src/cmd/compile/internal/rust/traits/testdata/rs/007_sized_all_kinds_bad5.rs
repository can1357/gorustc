#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

struct Tail<T: ?Sized> { a: u8, t: T }
struct Plain { a: u8 }
trait Tr {}
fn need_sized<T>() { loop {} }
fn gn<T: ?Sized>() { loop {} }
fn gen_sized<T>() { loop {} }

mod check {
    use super::*;
    fn c<T: ?Sized>() { need_sized::<T>(); }
}
