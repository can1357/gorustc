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

mod check_0 {
    use super::*;
    fn one<T: One>(x: T) -> T { x }
fn c() { let _x = one(1); }
}
mod check_1 {
    use super::*;
    fn two<T: Two>(x: T) -> T { x }
fn c() { let x = two(1); let _: u8 = x; let y = two(1); let _: i32 = y; }
}
