#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

trait Iter { type Item; }
trait IntoIter { type Item; type IntoIt: Iter<Item = Self::Item>; }
struct Vec<T>(*const T);
struct VecIntoIter<T>(*const T);
struct Map<I, F>(I, F);
struct Rev<I>(I);
struct Enumerate<I>(I);
impl<T> Iter for VecIntoIter<T> { type Item = T; }
impl<T> IntoIter for Vec<T> { type Item = T; type IntoIt = VecIntoIter<T>; }
impl<I: Iter> IntoIter for I { type Item = <I as Iter>::Item; type IntoIt = I; }
impl<I: Iter> Iter for Rev<I> { type Item = <I as Iter>::Item; }
impl<I: Iter> Iter for Enumerate<I> { type Item = (usize, <I as Iter>::Item); }
fn gen_iter<I: Iter<Item = u8>>() { loop {} }
fn gen_into<C: IntoIter>() { loop {} }

mod check {
    use super::*;
    fn c() { let _: <VecIntoIter<u8> as Iter>::Item = 0u16; }
}
