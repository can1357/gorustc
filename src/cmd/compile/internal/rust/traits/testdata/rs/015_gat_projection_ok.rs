#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

trait Lend { type Item<U>; }
struct L;
impl Lend for L { type Item<U> = (U, u8); }
fn gl<T: Lend>() { loop {} }

mod check_0 {
    use super::*;
    fn c(x: (u16, u8)) -> <L as Lend>::Item<u16> { x }
}
mod check_1 {
    use super::*;
    fn c(x: ((bool, u8), u8)) -> <L as Lend>::Item<<L as Lend>::Item<bool>> { x }
}
mod check_2 {
    use super::*;
    fn c<T: Lend>(x: <T as Lend>::Item<u8>) -> <T as Lend>::Item<u8> { x }
}
