#![feature(type_alias_impl_trait, coroutines, stmt_expr_attributes)]
#![allow(unused)]
use std::collections::{BTreeMap, HashMap};
use std::fmt::Debug;
use std::future::Future;
use std::pin::Pin;

pub mod m {
    pub struct S<T>(pub T);
    pub fn mk() -> impl Iterator<Item = u8> { 0..3u8 }
}
pub enum E { A, B(u8) }
pub trait Tr { fn it(&self) -> impl Iterator<Item = u8>; }
pub type Alias = impl Debug;
#[define_opaque(Alias)]
fn alias() -> Alias { 1u8 }
fn foo(x: u8) -> u8 { x }
fn gener<T>(_: T) {}
async fn af() -> u8 { 1 }
fn opq_fn() -> impl Fn(i32) -> i32 { |x| x + 1 }
fn opq_fn_send() -> impl Fn() + Send { || () }
fn opq_fnmut() -> impl FnMut(u8) -> bool { |x| x > 0 }
fn opq_debug_send() -> impl Debug + Send { 1u8 }
fn opq_asyncfn() -> impl AsyncFn() -> u8 { async || 1 }
fn opq_fut() -> impl Future<Output = u8> { async { 1 } }
fn rpitit<T: Tr>(t: T) { let v40 = t.it(); }
fn main() {
    let v01: Vec<i32> = Vec::new();
    let v02: HashMap<String, Vec<u8>> = HashMap::new();
    let v03: Option<&str> = None;
    let v04: Result<u8, String> = Ok(1);
    let v05: Box<dyn Iterator<Item = u8>> = Box::new(0..1u8);
    let v06: Box<dyn Fn(i32) -> i32 + Send> = Box::new(|x| x);
    let v07 = std::rc::Rc::new(std::cell::RefCell::new(3u8));
    let v08 = 0..3u8;
    let v09 = m::S(1u16);
    let v10 = |x: u8| x;
    let v11 = async { 1 };
    let v12 = m::mk();
    let v13 = opq_fn();
    let v14 = opq_fn_send();
    let v15 = opq_fnmut();
    let v16 = opq_debug_send();
    let v17 = af();
    let v18 = opq_asyncfn();
    let v19 = opq_fut();
    let v20 = alias();
    let v21 = async |x: u8| x;
    let v22 = #[coroutine] || { yield 1u8; };
    let v23: fn(u8) -> u8 = foo;
    let v24 = foo;
    let v25 = gener::<u8>;
    let v26 = Vec::<u8>::new;
    let v27: (i32, String) = (1, String::new());
    let v28: [Vec<u8>; 3] = [Vec::new(), Vec::new(), Vec::new()];
    let v29: Box<dyn Iterator<Item = String> + Send + Sync> = Box::new(Vec::new().into_iter());
    let v30: &dyn std::fmt::Display = &1u8;
    let v31: BTreeMap<u8, u8> = BTreeMap::new();
    let v32 = std::path::PathBuf::new();
    let v33 = std::sync::Arc::new(std::sync::Mutex::new(1u8));
    let v34 = std::io::Error::other("x");
    let v35: std::fmt::Result = Ok(());
    let v36 = std::num::NonZero::new(1u32).unwrap();
    let v37 = std::cell::Cell::new(1u8);
    let v38: Option<fn(u8)> = None;
    let v39 = E::A;
    let v41 = std::marker::PhantomData::<u8>;
    let v42 = (0..3u8).map(|x| x);
    let v43: Pin<Box<dyn Future<Output = ()>>> = Box::pin(async {});
    let v44 = E::B;
    let v45 = m::S::<u8>;
    let v46: Option<Box<dyn Debug + Send>> = None;
    let v47 = #[coroutine] static || { yield 1u8; };
    let v48: *const [u8] = &[1u8][..];
    let v49 = String::from("x").chars();
    let v50: std::borrow::Cow<'static, str> = std::borrow::Cow::Borrowed("x");
}
