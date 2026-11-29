#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

struct Wrap<T>(T);
struct Bound<T: Copy>(T);
struct NC;
trait Tr { type A; }
impl Tr for u16 { type A = u8; }
trait Future2 {}
fn gs<T>() { loop {} }
fn gu<T: ?Sized>() { loop {} }

mod check {
    use super::*;
    fn c(_: &mut Wrap<dyn Future2>) {}
}
