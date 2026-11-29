#![feature(unsize, coerce_unsized, discriminant_kind, ptr_metadata, tuple_trait, auto_traits,
    negative_impls, marker_trait_attr, unboxed_closures, fn_traits,
    coroutines, coroutine_trait, rustc_attrs, fn_static)]
#![allow(incomplete_features, dead_code, unused, internal_features, non_camel_case_types)]
use std::marker::{PhantomData, Unsize, DiscriminantKind, Tuple};
use std::ops::{CoerceUnsized, Coroutine, FnPtr};
use std::ptr::{Pointee, DynMetadata};
use std::future::Future;
use std::mem::ManuallyDrop;

struct Rc<T>(*const T);
impl<T> !Send for Rc<T> {}
struct Ptr(*const u8);
unsafe impl Send for Ptr {}
struct Node { next: Option<Box<Node>>, v: u32 }
struct HoldsRc { r: Rc<u8> }
struct Gen<T>(T);
struct Phantom<T>(PhantomData<T>);
fn need_send<T: Send + ?Sized>() { loop {} }
fn gn<T>() { loop {} }
fn gen_send<T: Send>() { loop {} }
trait Tr {}

mod check_0 {
    use super::*;
    fn c() { need_send::<Node>(); }
}
mod check_3 {
    use super::*;
    fn c() { need_send::<Ptr>(); }
}
mod check_5 {
    use super::*;
    fn c() { need_send::<Gen<Gen<(u8, [u16; 4])>>>(); }
}
mod check_8 {
    use super::*;
    fn c<T: Send>() { need_send::<Gen<(T, u8)>>(); }
}
mod check_9 {
    use super::*;
    fn c() { need_send::<[Node]>(); }
}
mod check_10 {
    use super::*;
    fn c() { need_send::<dyn Tr + Send>(); }
}
