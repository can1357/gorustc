#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

fn need_tuple<T: Tuple>() { loop {} }
fn need_fnptr<T: FnPtr>() { loop {} }

mod check_0 {
    use super::*;
    fn c() { need_tuple::<(u8, u16)>(); }
}
mod check_1 {
    use super::*;
    fn c() { need_tuple::<()>(); }
}
mod check_3 {
    use super::*;
    fn c() { need_fnptr::<fn(u8) -> u8>(); }
}
