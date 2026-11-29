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

mod check_0 {
    use super::*;
    fn c() { let _: <VecIntoIter<u8> as Iter>::Item = 0u8; }
}
mod check_1 {
    use super::*;
    fn c(x: VecIntoIter<u16>) -> <Vec<u16> as IntoIter>::IntoIt { x }
}
mod check_2 {
    use super::*;
    fn c() { let _: <<Vec<u16> as IntoIter>::IntoIt as Iter>::Item = 0u16; }
}
mod check_3 {
    use super::*;
    fn c() { let _: <Rev<Enumerate<VecIntoIter<bool>>> as Iter>::Item = (0usize, true); }
}
mod check_4 {
    use super::*;
    fn c() { let _: <Rev<VecIntoIter<i8>> as IntoIter>::Item = 0i8; }
}
mod check_5 {
    use super::*;
    fn c<I: Iter<Item = u8>>(x: <Rev<I> as Iter>::Item) -> u8 { x }
}
mod check_6 {
    use super::*;
    fn c<I: Iter<Item = u8>>(x: <I as Iter>::Item) -> u8 { x }
}
mod check_7 {
    use super::*;
    fn c<C: IntoIter>(x: <C as IntoIter>::Item) -> <C as IntoIter>::Item { x }
}
mod check_8 {
    use super::*;
    fn c<C: IntoIter>(x: <<C as IntoIter>::IntoIt as Iter>::Item) -> <C as IntoIter>::Item { x }
}
mod check_9 {
    use super::*;
    fn want<T: IntoIter<IntoIt = U>, U>(_: PhantomData<T>) -> PhantomData<U> { PhantomData }
fn c() { let x = want(PhantomData::<Vec<u8>>); let _: PhantomData<VecIntoIter<u8>> = x; }
}
