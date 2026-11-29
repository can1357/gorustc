#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

trait Rec {}
struct Wr<T>(T);
impl<T: Rec> Rec for Wr<T> {}
trait Ind {}
impl<T: Ind> Ind for Wr<T> {}
impl<T> Ind for Box<T> where Wr<Box<T>>: Ind {}
fn need_rec<T: Rec>() { loop {} }
fn need_ind<T: Ind>() { loop {} }

mod check {
    use super::*;
    fn c() { need_rec::<Wr<Wr<u8>>>(); }
}
