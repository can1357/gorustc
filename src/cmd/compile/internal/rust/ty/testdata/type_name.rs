#![feature(adt_const_params, unsized_const_params, pattern_types, pattern_type_macro)]
#![allow(dead_code, incomplete_features)]
use std::any::type_name;
use std::fmt::Debug;
use std::collections::HashMap;
use std::rc::Rc;
use std::cell::RefCell;
use std::marker::ConstParamTy;

struct Wrapper<T, U = u16>(T, U);
struct Arr<const N: usize>;
struct Ch<const C: char>;
struct B<const X: bool>;
struct I<const X: i8>;
struct S<const X: &'static str>;
#[derive(PartialEq, Eq, ConstParamTy)]
struct P { a: u8, b: bool }
struct WP<const X: P>;
#[derive(PartialEq, Eq, ConstParamTy)]
enum E { A, B(u8), C { x: u8 } }
struct WE<const X: E>;
trait Tr<T> { type Out; }
trait Sup: Iterator<Item = u8> {}
struct St;
impl St { fn f() -> &'static str { struct Inner; type_name::<Inner>() } }
trait T2 { fn g() -> &'static str; }
impl T2 for St { fn g() -> &'static str { struct Inner2; type_name::<Inner2>() } }
mod m { pub fn h() -> &'static str { struct Deep<T>(T); std::any::type_name::<Deep<u8>>() }
  impl super::St { pub fn k() -> &'static str { struct I3; std::any::type_name::<I3>() } } }
fn foo(_: u8) {}
fn gener<T>(_: T) {}
macro_rules! p { ($($t:ty),* $(,)?) => { $( println!("{}", type_name::<$t>()); )* } }
fn main() {
    p!(bool, char, i8, i16, i32, i64, i128, isize, u8, u16, u32, u64, u128, usize, f32, f64, str, (), (i32,), (i32, u8), !,
       &str, &mut [u8], [u8; 3], [[u16; 2]; 0], *const u8, *mut dyn Debug,
       Vec<i32>, Option<&'static str>, Result<Vec<u8>, String>, HashMap<String, Vec<u8>>,
       Box<dyn Fn(i32) -> i32>, Box<dyn FnMut()>, Box<dyn FnOnce(u8, u16) + Send>,
       dyn Iterator<Item = u8>, dyn Debug + Send + Sync, dyn Send + Sync, dyn std::any::Any + Sync + Send,
       dyn Tr<u8, Out = i32>, dyn Sup, dyn Sup + Send,
       fn(), fn(u8) -> u8, unsafe extern "C" fn(i32, ...) -> i32, extern "C" fn(), unsafe fn() -> !, extern "system" fn(u8),
       fn(&u8) -> &u8, for<'a> fn(&'a str), &'static dyn Fn(&u8),
       Wrapper<u8>, Wrapper<u8, u32>, Wrapper<Wrapper<i8>, u16>, Arr<3>, Arr<{usize::MAX}>, Ch<'a'>, Ch<'\n'>, Ch<'\''>, B<true>, I<-5>, I<{i8::MIN}>, I<{i8::MAX}>,
       S<"hi\"x">, WP<{P{a:1,b:true}}>, WE<{E::A}>, WE<{E::B(3)}>, WE<{E::C{x:4}}>,
       Rc<RefCell<Vec<u8>>>, std::pin::Pin<Box<dyn std::future::Future<Output = ()> + Send>>,
       std::pat::pattern_type!(u32 is 1..), std::pat::pattern_type!(i8 is -3..=4),
       std::num::NonZero<u32>, Option<std::ptr::NonNull<u8>>, std::marker::PhantomData<fn() -> u8>,
       &&mut &u8, Box<[u8]>, Box<str>, [&str; 2], (fn(), [u8; 1]),
    );
    println!("{}", St::f()); println!("{}", St::g()); println!("{}", m::h()); println!("{}", St::k());
    println!("{}", std::any::type_name_of_val(&foo));
    println!("{}", std::any::type_name_of_val(&gener::<u8>));
    println!("{}", std::any::type_name_of_val(&std::mem::drop::<Vec<u8>>));
    println!("{}", std::any::type_name_of_val(&Vec::<u8>::new));
    println!("{}", std::any::type_name_of_val(&<u8 as Clone>::clone));
    println!("{}", std::any::type_name_of_val(&<St as T2>::g));
    println!("{}", std::any::type_name_of_val(&St::f));
    let c = |x: u8| x; println!("{}", std::any::type_name_of_val(&c));
    struct Local; println!("{}", type_name::<Local>());
    println!("{}", std::any::type_name_of_val(&Some::<u8>));
}
