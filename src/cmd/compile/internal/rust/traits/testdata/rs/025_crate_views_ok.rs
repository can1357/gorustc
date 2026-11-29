#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

trait Borrow<B: ?Sized> {}
impl<T: ?Sized> Borrow<T> for T {}
fn want<B: ?Sized, T: Borrow<B> + ?Sized>(t: &T) -> &B { loop {} }
 struct BStr([u8]);
 impl Borrow<BStr> for [u8] {}
trait Marker {}
 impl Marker for u8 {}

mod check_4 {
    use super::*;
    fn c(x: &[u8]) { let _: &BStr = want(x); }
}
mod check_6 {
    use super::*;
    fn c() { fn n<T: Marker>() {} n::<u8>(); }
}
mod check_7 {
    use super::*;
    fn c() { fn n<T: Marker>() {} n::<u8>(); }
}
mod check_9 {
    use super::*;
    fn c(x: &[u8]) { let _: &[u8] = want(x); }
}
