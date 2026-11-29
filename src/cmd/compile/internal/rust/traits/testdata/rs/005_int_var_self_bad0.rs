#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

trait One {}
trait Two {}
trait Spec {}
impl One for u8 {}
impl Two for u8 {}
impl Two for i32 {}
impl Spec for String {}
struct String;

mod check {
    use super::*;
    fn spec<T: Spec>(x: T) -> T { x }
fn c() { spec(1); }
}
