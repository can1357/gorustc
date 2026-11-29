#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

trait Len { type L; }
impl<const N: usize> Len for [u8; N] { type L = [u16; N]; }
trait Exact {}
impl Exact for [u8; 4] {}
fn need_len<T: Len>() { loop {} }
fn need_exact<T: Exact>() { loop {} }
fn gn<const N: usize>() { loop {} }

mod check_0 {
    use super::*;
    fn c(x: [u16; 3]) -> <[u8; 3] as Len>::L { x }
}
mod check_1 {
    use super::*;
    fn c() { need_len::<[u8; 3]>(); }
}
mod check_3 {
    use super::*;
    fn c() { need_exact::<[u8; 4]>(); }
}
mod check_5 {
    use super::*;
    fn c<const N: usize>(x: [u16; N]) -> <[u8; N] as Len>::L { x }
}
