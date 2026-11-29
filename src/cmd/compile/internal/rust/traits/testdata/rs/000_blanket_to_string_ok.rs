#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

trait Display {}
trait ToString {}
struct S;
struct NoDisplay;
struct W<T>(T);
impl Display for S {}
impl<T: Display> Display for W<T> {}
impl<T: Display + ?Sized> ToString for T {}
impl Display for str {}
fn need_to_string<T: ToString + ?Sized>() { loop {} }
fn generic<T: Display>() { loop {} }

mod check_0 {
    use super::*;
    fn c() { need_to_string::<S>(); }
}
mod check_1 {
    use super::*;
    fn c() { need_to_string::<W<W<S>>>(); }
}
mod check_4 {
    use super::*;
    fn c() { need_to_string::<str>(); }
}
mod check_5 {
    use super::*;
    fn c<T: Display>() { need_to_string::<T>(); }
}
mod check_6 {
    use super::*;
    fn c<T: Display>() { need_to_string::<W<T>>(); }
}
