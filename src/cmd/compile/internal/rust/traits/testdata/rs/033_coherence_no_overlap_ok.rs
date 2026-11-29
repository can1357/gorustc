#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

trait Tr {}
struct MyString;
struct Vec<T>(*const T);
impl<T: Copy> Tr for T {}
impl Tr for MyString {}
impl<T> Tr for Vec<T> {}
trait Other {}
struct W<A, B>(A, B);
impl<T: Other> Tr for W<T, MyString> {}
impl<T: Other> Tr for Box<W<T, u8>> {}

mod check_0 {
    use super::*;
    fn c() {}
}
mod check_1 {
    use super::*;
    fn c() {}
}
mod check_2 {
    use super::*;
    fn c() {}
}
mod check_3 {
    use super::*;
    fn c() {}
}
mod check_4 {
    use super::*;
    fn c() {}
}
mod check_5 {
    use super::*;
    fn c() {}
}
