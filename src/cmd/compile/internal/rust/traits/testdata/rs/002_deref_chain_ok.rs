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
struct Rc<T: ?Sized>(*const T);
struct Str;
struct Strg(Str);
impl<T: ?Sized> Deref for Rc<T> { type Target = T; }
impl Deref for Strg { type Target = Str; }
impl<T: ?Sized> Deref for &T { type Target = T; }

mod check_0 {
    use super::*;
    fn c(x: Strg) -> <Rc<Strg> as Deref>::Target { x }
}
mod check_1 {
    use super::*;
    fn c(x: Str) -> <<Rc<Strg> as Deref>::Target as Deref>::Target { x }
}
mod check_2 {
    use super::*;
    fn c(x: &[u8]) -> &<&[u8] as Deref>::Target { x }
}
mod check_3 {
    use super::*;
    fn need<T: Deref + ?Sized>() {} fn c() { need::<Rc<[u8]>>(); }
}
