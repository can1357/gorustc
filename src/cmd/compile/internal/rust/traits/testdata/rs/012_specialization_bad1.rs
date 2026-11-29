#![feature(specialization)]
#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

trait Spec { type Out; }
impl<T> Spec for T { default type Out = u8; }
impl Spec for u32 { type Out = u16; }
fn gs<T>() { loop {} }
fn need_spec<T: Spec>() { loop {} }

mod check {
    use super::*;
    fn c<T>(x: <T as Spec>::Out) -> u8 { x }
}
