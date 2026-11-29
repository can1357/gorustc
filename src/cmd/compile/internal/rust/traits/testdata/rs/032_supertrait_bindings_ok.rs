#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

trait Deref { type Target: ?Sized; }
trait DerefMut: Deref {}
struct B<T>(T);
impl<T> Deref for B<T> { type Target = T; }
impl<T> DerefMut for B<T> {}
fn dm<T: DerefMut<Target = u8>>() { loop {} }
fn d<T: DerefMut>() { loop {} }

mod check_0 {
    use super::*;
    fn c<T: DerefMut<Target = u8>>(x: <T as Deref>::Target) -> u8 { x }
}
mod check_1 {
    use super::*;
    fn c<T: DerefMut>() { fn n<X: Deref>() {} n::<T>(); }
}
mod check_2 {
    use super::*;
    fn c<T: DerefMut>() { fn n<X: Deref>() {} n::<T>(); }
}
mod check_3 {
    use super::*;
    fn c<T: DerefMut>(x: <B<T> as Deref>::Target) -> T { x }
}
mod check_4 {
    use super::*;
    fn c() { fn n<X: DerefMut>() {} n::<B<u8>>(); }
}
