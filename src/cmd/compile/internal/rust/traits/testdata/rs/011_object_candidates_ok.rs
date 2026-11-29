#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

trait Super { type A; }
trait Sub: Super<A = u8> {}
trait Other {}
fn need_super<T: Super + ?Sized>() { loop {} }

mod check_0 {
    use super::*;
    fn c() { need_super::<dyn Sub<A = u8>>(); }
}
mod check_1 {
    use super::*;
    fn c(x: <dyn Sub<A = u8> as Super>::A) -> u8 { x }
}
mod check_3 {
    use super::*;
    fn c(x: <dyn Super<A = u16> as Super>::A) -> u16 { x }
}
mod check_4 {
    use super::*;
    fn need<T: Send + ?Sized>() {} fn c() { need::<dyn Other + Send>(); }
}
