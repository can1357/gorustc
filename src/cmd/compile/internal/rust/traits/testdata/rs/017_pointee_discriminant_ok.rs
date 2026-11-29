#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

enum E { A, B }
struct Tail { a: u8, t: [u16] }
struct Gen<T: ?Sized> { a: u8, t: T }
trait Tr {}
fn gp<T: ?Sized>() { loop {} }
fn gs<T>() { loop {} }

mod check_0 {
    use super::*;
    fn c(x: <E as DiscriminantKind>::Discriminant) -> isize { x }
}
mod check_1 {
    use super::*;
    fn c(x: <u32 as DiscriminantKind>::Discriminant) -> u8 { x }
}
mod check_2 {
    use super::*;
    fn d<T: DiscriminantKind>(_: &T) -> <T as DiscriminantKind>::Discriminant { loop {} } fn c() { let _: u8 = d(&7); }
}
mod check_3 {
    use super::*;
    fn d<T: DiscriminantKind>(_: &T) -> <T as DiscriminantKind>::Discriminant { loop {} } fn c() { let _: u8 = d(&7.0); }
}
mod check_4 {
    use super::*;
    fn c<T>(x: <T as DiscriminantKind>::Discriminant) -> <T as DiscriminantKind>::Discriminant { x }
}
mod check_5 {
    use super::*;
    fn c(x: <[u8] as Pointee>::Metadata) -> usize { x }
}
mod check_6 {
    use super::*;
    fn c(x: <u8 as Pointee>::Metadata) -> () { x }
}
mod check_7 {
    use super::*;
    fn c(x: <str as Pointee>::Metadata) -> usize { x }
}
mod check_8 {
    use super::*;
    fn c(x: <dyn Tr as Pointee>::Metadata) -> DynMetadata<dyn Tr> { x }
}
mod check_9 {
    use super::*;
    fn c(x: <Tail as Pointee>::Metadata) -> usize { x }
}
mod check_10 {
    use super::*;
    fn c(x: <Gen<Gen<[u8]>> as Pointee>::Metadata) -> usize { x }
}
mod check_11 {
    use super::*;
    fn c<T: ?Sized>(x: <T as Pointee>::Metadata) -> <T as Pointee>::Metadata { x }
}
mod check_12 {
    use super::*;
    fn c<T>(x: <T as Pointee>::Metadata) -> () { x }
}
mod check_13 {
    use super::*;
    fn c<T: ?Sized>(x: <Gen<T> as Pointee>::Metadata) -> <T as Pointee>::Metadata { x }
}
