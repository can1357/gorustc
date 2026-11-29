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

mod check_0 {
    use super::*;
    fn c(x: <u32 as Spec>::Out) -> u16 { x }
}
mod check_2 {
    use super::*;
    const _: () = assert!(std::mem::size_of::<<i8 as Spec>::Out>() == 1);
}
mod check_3 {
    use super::*;
    const _: () = assert!(std::mem::size_of::<<i16 as Spec>::Out>() == 1);
}
mod check_5 {
    use super::*;
    fn c() { need_spec::<u32>(); }
}
mod check_6 {
    use super::*;
    fn c() { need_spec::<u64>(); }
}
