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
impl Display for u8 {}
fn need_display<T: Display>(t: T) { loop {} }

mod check_0 {
    use super::*;
    fn mk() -> impl Display { 0u8 } fn c() { need_display(mk()); }
}
mod check_1 {
    use super::*;
    fn mk() -> impl Display { 0u8 } fn c() { need_display(mk()); }
}
mod check_2 {
    use super::*;
    fn mk() -> impl Display { 0u8 } fn c() { need_display(mk()); }
}
mod check_3 {
    use super::*;
    fn mk() -> impl Display { 0u8 } fn c() { need_display(mk()); }
}
mod check_5 {
    use super::*;
    fn mk() -> impl Display { 0u8 } fn need<T: Send>(_: T) {} fn c() { need(mk()); }
}
