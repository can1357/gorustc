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
struct VecIntoIter<T>(*const T);
struct Map<I, F>(I, F);
struct Filter<I, P>(I, P);
struct Rev<I>(I);
struct Enumerate<I>(I);
struct Take<I>(I);
impl<T> Iter for VecIntoIter<T> { type Item = T; }
impl<B, I: Iter, F: FnMut(<I as Iter>::Item) -> B> Iter for Map<I, F> { type Item = B; }
impl<I: Iter, P: FnMut(&<I as Iter>::Item) -> bool> Iter for Filter<I, P> { type Item = <I as Iter>::Item; }
impl<I: Iter> Iter for Rev<I> { type Item = <I as Iter>::Item; }
impl<I: Iter> Iter for Enumerate<I> { type Item = (usize, <I as Iter>::Item); }
impl<I: Iter> Iter for Take<I> { type Item = <I as Iter>::Item; }
fn to_u16(x: (usize, u8)) -> u16 { loop {} }
fn keep(x: &(usize, u8)) -> bool { loop {} }

mod check_0 {
    use super::*;
    fn c(x: <Map<Filter<Rev<Enumerate<Take<VecIntoIter<u8>>>>, fn(&(usize, u8)) -> bool>, fn((usize, u8)) -> u16> as Iter>::Item) -> u16 { x }
}
mod check_1 {
    use super::*;
    fn c(x: <Filter<Enumerate<VecIntoIter<u8>>, fn(&(usize, u8)) -> bool> as Iter>::Item) -> (usize, u8) { x }
}
mod check_3 {
    use super::*;
    fn c() { fn n<I: Iter>() {} n::<Map<Enumerate<VecIntoIter<u8>>, fn((usize, u8)) -> u16>>(); }
}
