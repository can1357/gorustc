// Differential test crate for gorustc's v0 symbol mangling.
#![no_std]
#![feature(f16, f128, extern_types, adt_const_params, unsized_const_params, pattern_types, pattern_type_macro, rustc_attrs, coroutines, coroutine_trait, stmt_expr_attributes, gen_blocks, unboxed_closures, fn_traits)]
#![allow(incomplete_features, internal_features, dead_code, unused, stable_features)]

extern crate alloc;

use alloc::boxed::Box;
use alloc::string::String;
use alloc::vec::Vec;
use core::any::Any;
use core::future::Future;
use core::marker::ConstParamTy;
use core::ops::{Coroutine, Fn, FnMut, FnOnce};
use core::pin::{Pin, pin};
use core::task::{Context, Waker};

// ---------------------------------------------------------------- helpers

#[inline(never)]
pub fn p<T: ?Sized>() -> usize {
    core::mem::size_of::<*const T>()
}

#[inline(never)]
pub fn g<T>(x: T) -> T {
    x
}

#[inline(never)]
pub fn two<A: ?Sized, B: ?Sized>() -> usize {
    0
}

#[inline(never)]
pub fn call_fn<F: Fn()>(f: F) {
    f()
}

#[inline(never)]
pub fn call_fn_mut<F: FnMut()>(mut f: F) {
    f()
}

#[inline(never)]
pub fn call_fn_once<F: FnOnce()>(f: F) {
    f()
}

#[inline(never)]
pub fn call_fn1<F: Fn(u8) -> u8>(f: F) -> u8 {
    f(1)
}

#[inline(never)]
pub fn cl<T: Clone>(x: &T) -> T {
    x.clone()
}

#[inline(never)]
pub fn dr<T>(x: T) {
    drop(x)
}

pub fn f0() {}

pub fn f1(x: u8) -> u8 {
    x
}

pub fn id<T>(x: T) -> T {
    x
}

// ---------------------------------------------------------------- types

pub struct S0;
pub struct W<T>(pub T);
pub struct Pair<A, B = u8>(pub A, pub B);
pub enum En<T> {
    A(T),
    B,
}
pub union Un {
    pub a: u32,
    pub b: f32,
}
pub struct Arr<const N: usize>([u8; N]);
pub struct HasDrop(pub u8);
impl Drop for HasDrop {
    fn drop(&mut self) {}
}

unsafe extern "C" {
    pub type Opaque;
}

pub mod m1 {
    pub mod m2 {
        pub struct Deep;
        pub fn deep() {}
        pub fn deep_g<T>() {}
    }
    pub fn _under() {}
}

pub mod r#match {
    pub fn r#fn() {}
}

pub mod 日本 {
    pub fn 東京() {}
    pub struct Ünï;
}

pub fn grüße() {}

// ---------------------------------------------------------------- traits

pub trait Tr {
    fn m(&self) -> u8;
    fn d(&self) -> u8 {
        7
    }
    fn dg<U>(&self, u: U) -> U
    where
        Self: Sized,
    {
        u
    }
}

pub trait GTr<A, B = u8> {
    fn gm(&self, a: A) -> B;
}

pub trait WithAssoc {
    type Out;
    fn wa(&self) -> Self::Out;
}

pub trait Dy {
    fn dm(&self) -> u8;
    fn by_val(self) -> u8
    where
        Self: Sized;
}

impl Tr for S0 {
    fn m(&self) -> u8 {
        1
    }
}

impl<T: Copy> Tr for W<T> {
    fn m(&self) -> u8 {
        2
    }
}

impl Tr for u8 {
    fn m(&self) -> u8 {
        3
    }
}

impl Tr for &str {
    fn m(&self) -> u8 {
        4
    }
}

impl Tr for [u8] {
    fn m(&self) -> u8 {
        5
    }
}

impl Tr for (u8, i8) {
    fn m(&self) -> u8 {
        6
    }
}

impl Tr for fn(u8) -> u8 {
    fn m(&self) -> u8 {
        8
    }
}

impl Tr for dyn Dy {
    fn m(&self) -> u8 {
        9
    }
}

impl<const N: usize> Tr for [u8; N] {
    fn m(&self) -> u8 {
        N as u8
    }
}

impl GTr<i32> for S0 {
    fn gm(&self, a: i32) -> u8 {
        a as u8
    }
}

impl<T: Copy> GTr<T, T> for W<T> {
    fn gm(&self, a: T) -> T {
        a
    }
}

impl WithAssoc for S0 {
    type Out = u16;
    fn wa(&self) -> u16 {
        1
    }
}

impl Dy for S0 {
    fn dm(&self) -> u8 {
        1
    }
    fn by_val(self) -> u8 {
        2
    }
}

impl Dy for u8 {
    fn dm(&self) -> u8 {
        *self
    }
    fn by_val(self) -> u8 {
        self
    }
}

impl<T> W<T> {
    pub fn new(t: T) -> Self {
        W(t)
    }
    pub fn get<U>(&self, u: U) -> U {
        u
    }
    pub fn nested(&self) -> u8 {
        fn inner() -> u8 {
            1
        }
        inner()
    }
}

impl<const N: usize> Arr<N> {
    pub fn len(&self) -> usize {
        fn inner_arr() -> u8 {
            2
        }
        inner_arr();
        N
    }
}

pub struct Pr<A, B>(A, B);
impl<I: Iterator> Tr for Pr<I, I::Item> {
    fn m(&self) -> u8 {
        fn inner_proj() -> u8 {
            3
        }
        inner_proj()
    }
}

impl S0 {
    pub fn inherent(&self) -> u8 {
        0
    }
    pub fn inherent_g<T>(&self, t: T) -> T {
        t
    }
}

impl m1::m2::Deep {
    pub fn far_impl(&self) {}
}

// ---------------------------------------------------------------- const params

#[derive(PartialEq, Eq, ConstParamTy)]
pub struct CP {
    pub a: u8,
    pub b: bool,
}

#[derive(PartialEq, Eq, ConstParamTy)]
pub struct CT(pub u16, pub char);

#[derive(PartialEq, Eq, ConstParamTy)]
pub struct CU;

#[derive(PartialEq, Eq, ConstParamTy)]
pub enum CE {
    A,
    B(u8),
    C { x: i32, y: bool },
}

#[inline(never)]
pub fn cu<const N: usize>() -> usize {
    N
}
#[inline(never)]
pub fn cu8<const N: u8>() -> u8 {
    N
}
#[inline(never)]
pub fn cu128<const N: u128>() -> u128 {
    N
}
#[inline(never)]
pub fn ci8<const N: i8>() -> i8 {
    N
}
#[inline(never)]
pub fn ci32<const N: i32>() -> i32 {
    N
}
#[inline(never)]
pub fn ci128<const N: i128>() -> i128 {
    N
}
#[inline(never)]
pub fn cb<const B: bool>() -> bool {
    B
}
#[inline(never)]
pub fn cc<const C: char>() -> char {
    C
}
#[inline(never)]
pub fn cadt<const X: CP>() -> u8 {
    0
}
#[inline(never)]
pub fn ctuple<const X: CT>() -> u8 {
    0
}
#[inline(never)]
pub fn cunit<const X: CU>() -> u8 {
    0
}
#[inline(never)]
pub fn cenum<const X: CE>() -> u8 {
    0
}
#[inline(never)]
pub fn ctup<const X: (u8, bool)>() -> u8 {
    0
}
#[inline(never)]
pub fn carr<const X: [u8; 3]>() -> u8 {
    0
}
#[inline(never)]
pub fn cstr<const X: &'static str>() -> u8 {
    0
}
#[inline(never)]
pub fn cslice<const X: &'static [u8]>() -> u8 {
    0
}
#[inline(never)]
pub fn cref<const X: &'static u8>() -> u8 {
    0
}
#[inline(never)]
pub fn tc_mix<T, const N: usize>() -> usize {
    N
}

pub fn roots_consts() {
    cu::<0>();
    cu::<1>();
    cu::<62>();
    cu::<4096>();
    cu::<{ usize::MAX }>();
    cu8::<255>();
    cu128::<{ u128::MAX }>();
    cu128::<0x1234_5678_9abc_def0_1122_3344_5566_7788>();
    ci8::<0>();
    ci8::<-1>();
    ci8::<{ i8::MIN }>();
    ci8::<127>();
    ci32::<-100000>();
    ci128::<{ i128::MIN }>();
    ci128::<12>();
    cb::<true>();
    cb::<false>();
    cc::<'a'>();
    cc::<'ü'>();
    cc::<'\u{10FFFF}'>();
    cadt::<{ CP { a: 3, b: true } }>();
    ctuple::<{ CT(7, 'x') }>();
    cunit::<{ CU }>();
    cenum::<{ CE::A }>();
    cenum::<{ CE::B(9) }>();
    cenum::<{ CE::C { x: -2, y: false } }>();
    ctup::<{ (1, true) }>();
    carr::<{ [1, 1, 2] }>();
    cstr::<"abc">();
    cstr::<"">();
    cstr::<"ünï">();
    cslice::<{ &[1, 2, 1] }>();
    cref::<{ &5 }>();
    tc_mix::<u8, 3>();
    tc_mix::<Arr<4>, 4>();
}

// ---------------------------------------------------------------- roots: types

pub fn roots_prims() {
    p::<bool>();
    p::<char>();
    p::<str>();
    p::<i8>();
    p::<i16>();
    p::<i32>();
    p::<i64>();
    p::<i128>();
    p::<isize>();
    p::<u8>();
    p::<u16>();
    p::<u32>();
    p::<u64>();
    p::<u128>();
    p::<usize>();
    p::<f16>();
    p::<f32>();
    p::<f64>();
    p::<f128>();
    p::<!>();
    p::<()>();
}

pub fn roots_compound() {
    p::<&u8>();
    p::<&mut u8>();
    p::<*const u8>();
    p::<*mut u8>();
    p::<[u8]>();
    p::<[u8; 0]>();
    p::<[u8; 3]>();
    p::<[[u8; 2]; 70]>();
    p::<(u8,)>();
    p::<(u8, i8)>();
    p::<(u8, (i8, (u16, ())))>();
    p::<&[&str]>();
    p::<*const [*mut str]>();
    p::<&&&u8>();
    p::<&mut &mut [&u8; 2]>();
    p::<fn()>();
    p::<fn(u8) -> u8>();
    p::<unsafe fn()>();
    p::<extern "C" fn()>();
    p::<unsafe extern "C" fn(i32, ...) -> i32>();
    p::<extern "C-unwind" fn()>();
    p::<extern "system" fn()>();
    p::<extern "sysv64" fn(u8)>();
    p::<extern "rust-call" fn((u8,))>();
    p::<fn() -> !>();
    p::<fn(fn(u8)) -> fn() -> u8>();
    p::<dyn Any>();
    p::<dyn Any + Send>();
    p::<dyn Any + Send + Sync>();
    p::<dyn Send>();
    p::<dyn Fn()>();
    p::<dyn Fn(u8) -> u8>();
    p::<dyn FnMut(u8, (u16, i8))>();
    p::<dyn Iterator<Item = u8>>();
    p::<dyn Iterator<Item = (u8, u8)> + Send>();
    p::<dyn GTr<i32>>();
    p::<dyn GTr<i32, i64>>();
    p::<dyn WithAssoc<Out = u16>>();
    p::<dyn Tr>();
    p::<dyn Dy + Sync>();
    p::<S0>();
    p::<W<u8>>();
    p::<W<W<u8>>>();
    p::<Pair<u8>>();
    p::<Pair<u8, u8>>();
    p::<Pair<u8, i8>>();
    p::<En<char>>();
    p::<Un>();
    p::<Arr<5>>();
    p::<*const Opaque>();
    p::<&mut Opaque>();
    p::<m1::m2::Deep>();
    p::<日本::Ünï>();
    p::<pattern_type!(u32 is 1..)>();
    p::<pattern_type!(i8 is -5..=5)>();
    p::<pattern_type!(char is '\0'..='\u{D7FF}' | '\u{E000}'..='\u{10FFFF}')>();
    p::<pattern_type!(*const u8 is !null)>();
    p::<Option<u8>>();
    p::<Result<u8, ()>>();
    p::<Vec<u8>>();
    p::<String>();
    p::<Box<str>>();
    p::<Box<dyn Tr>>();
    p::<core::cell::Cell<u8>>();
    two::<u8, u8>();
    two::<str, [u8]>();
    two::<W<u8>, W<u8>>();
}

pub fn roots_fn_types() {
    g(f0);
    g(f1);
    g(id::<u8>);
    g(id::<W<u8>>);
    g(g::<u8>);
    g(<S0 as Tr>::m);
    g(W::<u8>::new);
    g(Some::<u8>);
    g(W::<u16>);
    g(En::<u8>::A);
}

// ---------------------------------------------------------------- roots: generics and backrefs

pub fn roots_backrefs() {
    p::<(u8, u8)>();
    p::<(&u8, &u8)>();
    p::<(&mut u8, &u8, &mut u8)>();
    p::<W<W<W<u8>>>>();
    p::<(W<u8>, W<u8>, W<W<u8>>)>();
    p::<Option<Option<Option<Option<u8>>>>>();
    p::<Vec<Vec<Vec<String>>>>();
    p::<(Vec<u8>, Vec<u8>)>();
    p::<fn(W<u8>) -> W<u8>>();
    p::<[W<(u8, W<u8>)>; 4]>();
    p::<(Box<dyn Tr>, Box<dyn Tr>)>();
    p::<Result<W<u8>, W<W<u8>>>>();
    p::<alloc::collections::BTreeMap<String, Vec<String>>>();
    p::<(m1::m2::Deep, W<m1::m2::Deep>)>();
    p::<(S0, Pair<S0, S0>, Pair<S0>)>();
    p::<(&str, &str, &[&str], &[&str])>();
    p::<([u8; 3], [u8; 3], [[u8; 3]; 3])>();
    p::<(fn(u8), fn(u8) -> u8, fn(fn(u8)))>();
    p::<(&dyn Fn(u8) -> u8, W<&dyn Fn(u8) -> u8>)>();
    p::<(Arr<3>, Arr<3>, Arr<4>)>();
    p::<En<En<En<W<u8>>>>>();
    p::<(*const W<u8>, *mut W<u8>, &W<u8>)>();
    two::<W<Vec<u8>>, Vec<W<u8>>>();
    two::<(u8, W<u8>), ((u8, W<u8>), u8)>();
    two::<Option<String>, Option<Option<String>>>();
    W::<u8>::new(1).get(W::<u8>::new(2));
    W::<W<u8>>::new(W(1)).get(W(W(1u8)));
    S0.inherent_g(W(W(W(0u8))));
    S0.dg(W(S0));
    m1::m2::deep_g::<m1::m2::Deep>();
    m1::m2::deep_g::<W<m1::m2::Deep>>();
}

// ---------------------------------------------------------------- roots: traits

pub fn roots_traits() {
    S0.m();
    S0.d();
    S0.dg(1u8);
    W(1u8).m();
    W(1u8).d();
    W(1u8).dg(2u16);
    3u8.m();
    3u8.d();
    "x".m();
    [1u8, 2].as_slice().m();
    (1u8, 2i8).m();
    (f1 as fn(u8) -> u8).m();
    [1u8, 2, 3].m();
    [0u8; 0].m();
    let d: &dyn Dy = &S0;
    d.m();
    d.dm();
    S0.gm(1i32);
    W(2u8).gm(3u8);
    S0.wa();
    S0.by_val();
    5u8.by_val();
    S0.inherent();
    W(0u8).nested();
    W(0i64).nested();
    Arr([0u8; 2]).len();
    Pr(core::iter::empty::<u8>(), 0u8).m();
    m1::m2::Deep.far_impl();
    let dg: &dyn GTr<i32> = &S0;
    dg.gm(1);
    let wa: &dyn WithAssoc<Out = u16> = &S0;
    wa.wa();
}

// ---------------------------------------------------------------- roots: closures

pub fn roots_closures() -> u8 {
    let a = || 1u8;
    g(a);
    let b = |x: u8| x;
    g(b);
    g(|| {
        let c = || 2u8;
        g(c)
    });
    call_fn(|| ());
    call_fn_mut(|| ());
    call_fn_once(|| ());
    let s = String::new();
    call_fn_once(move || drop(s));
    call_fn1(|x| x + 1);
    call_fn1(f1);
    gen_closure(5u8);
    gen_closure((5u8, 6i8));
    a() + b(1)
}

#[inline(never)]
pub fn gen_closure<T: Copy>(t: T) -> T {
    let c = move || t;
    let d = move || c();
    d()
}

// ---------------------------------------------------------------- roots: shims

#[track_caller]
pub fn tc() {}

pub fn reify_tc() -> fn() {
    tc
}

pub fn reify_virtual() -> fn(&'static (dyn Dy + 'static)) -> u8 {
    <dyn Dy as Dy>::dm
}

pub fn vtable_shim() -> Box<dyn FnOnce() -> usize> {
    let s = String::new();
    Box::new(move || s.len())
}

pub fn fnptr_shims() {
    call_fn(f0 as fn());
    call_fn_mut(f0 as fn());
    call_fn_once(f0 as fn());
    call_fn1(f1 as fn(u8) -> u8);
}

pub fn box_dyn_fn() -> Box<dyn Fn(u8) -> u8> {
    Box::new(f1 as fn(u8) -> u8)
}

pub fn clone_shims() {
    cl(&(1u8, 2u16));
    cl(&[1u8; 4]);
    cl(&(|| 1u8));
    cl(&(1u8, String::new()));
    cl(&[String::new(), String::new()]);
    cl(&(f1 as fn(u8) -> u8));
}

pub fn drops() {
    dr(HasDrop(1));
    dr(W(HasDrop(1)));
    dr((HasDrop(1), String::new()));
    dr([HasDrop(1), HasDrop(2)]);
    dr(En::A(HasDrop(1)));
    dr(Some(Vec::<HasDrop>::new()));
    dr(Box::new(1u8) as Box<dyn Any>);
    let s = String::new();
    dr(move || drop(s));
}

// ---------------------------------------------------------------- roots: coroutines

pub async fn af(x: u8) -> u8 {
    x
}

pub async fn ag<T>(x: T) -> T {
    x
}

pub fn roots_coroutines() {
    let w = Waker::noop();
    let mut cx = Context::from_waker(&w);
    let _ = pin!(af(1)).as_mut().poll(&mut cx);
    let _ = pin!(ag(2u16)).as_mut().poll(&mut cx);
    let _ = pin!(ag(W(2u8))).as_mut().poll(&mut cx);
    let _ = pin!(async { 3u8 }).as_mut().poll(&mut cx);
    let mut c = #[coroutine]
    || {
        yield 1u8;
        2u8
    };
    let _ = Pin::new(&mut c).resume(());
    let mut it = gen { yield 1u8; };
    let _ = it.next();
    let ac = async |x: u8| x;
    let _ = pin!(ac(1)).as_mut().poll(&mut cx);
    let _ = pin!(call_async_once(ac)).as_mut().poll(&mut cx);
}

#[inline(never)]
pub async fn call_async_once<F: AsyncFnOnce(u8) -> u8>(f: F) -> u8 {
    f(2).await
}

// ---------------------------------------------------------------- nested items and disambiguators

pub fn outer() -> u8 {
    let a = {
        fn bar() -> u8 {
            1
        }
        bar()
    };
    let b = {
        fn bar() -> u8 {
            2
        }
        bar()
    };
    let c = {
        fn bar() -> u8 {
            3
        }
        bar()
    };
    a + b + c
}

pub fn outer_impl() -> u8 {
    struct Local;
    impl Tr for Local {
        fn m(&self) -> u8 {
            10
        }
    }
    impl Local {
        fn own(&self) -> u8 {
            11
        }
    }
    Local.m() + Local.own()
}

pub fn names() {
    m1::m2::deep();
    m1::_under();
    r#match::r#fn();
    日本::東京();
    grüße();
}

// ---------------------------------------------------------------- statics and linkage names

pub static ST: u32 = 5;
pub static mut STM: u32 = 6;
pub static mut NSM: &mut [u8] = &mut [1, 2, 3];

#[unsafe(no_mangle)]
pub extern "C" fn nm_fn() {}

#[unsafe(no_mangle)]
pub static NM_STATIC: u8 = 0;

#[unsafe(export_name = "exported_by_name")]
pub fn en() {}

unsafe extern "C" {
    #[link_name = "real_c_name"]
    fn renamed();
    fn plain_c();
    static C_STATIC: u8;
}

pub fn call_foreign() -> u8 {
    unsafe {
        renamed();
        plain_c();
        C_STATIC
    }
}

#[rustc_std_internal_symbol]
pub fn internal_fn() {}

unsafe extern "Rust" {
    #[rustc_std_internal_symbol]
    fn __gorustc_internal_decl();
}

pub fn call_internal() {
    unsafe { __gorustc_internal_decl() }
}

#[inline]
pub fn inl() -> u8 {
    1
}

pub fn use_inl() -> u8 {
    inl()
}

// ---------------------------------------------------------------- deep nesting (backreferences)

pub struct T3<A, B, C>(pub A, pub B, pub C);

pub fn roots_deep() {
    p::<W<W<W<W<W<W<W<W<u8>>>>>>>>>();
    p::<(W<W<u8>>, W<W<u8>>, W<W<W<u8>>>, W<W<W<u8>>>)>();
    p::<T3<W<u8>, T3<W<u8>, W<i8>, u8>, T3<T3<W<u8>, W<i8>, u8>, W<u8>, W<i8>>>>();
    p::<Option<Result<Vec<Box<[W<(u8, u8)>]>>, W<Vec<Box<[W<(u8, u8)>]>>>>>>();
    p::<fn(fn(fn(W<u8>) -> W<u8>) -> W<u8>) -> fn(W<u8>) -> W<u8>>();
    p::<[[[[W<u8>; 2]; 3]; 2]; 3]>();
    p::<(&&&W<u8>, &&W<u8>, &W<u8>, W<u8>, &mut &&W<u8>)>();
    p::<En<(En<W<u8>>, En<(En<W<u8>>, u8)>)>>();
    p::<Pair<Pair<Pair<u8>>, Pair<Pair<u8>, Pair<u8>>>>();
    p::<Vec<(String, Vec<(String, Vec<(String, Vec<String>)>)>)>>();
    p::<alloc::collections::BTreeMap<Vec<String>, alloc::collections::BTreeMap<String, Vec<Vec<String>>>>>();
    p::<(dyn Fn(W<u8>) -> W<W<u8>>,)>();
    p::<Box<dyn Fn(Vec<W<u8>>) -> Vec<W<u8>>>>();
    p::<(*const *const *mut W<u8>, *mut *const *mut W<u8>)>();
    p::<W<(W<(W<(u8,)>,)>,)>>();
    p::<(Arr<1>, W<Arr<1>>, W<W<Arr<1>>>, [Arr<1>; 1])>();
    p::<core::cell::Cell<Option<core::cell::Cell<Option<W<u8>>>>>>();
    p::<(m1::m2::Deep, W<m1::m2::Deep>, W<W<m1::m2::Deep>>, (m1::m2::Deep,))>();
    p::<Result<Result<Result<u8, W<u8>>, W<u8>>, Result<u8, W<u8>>>>();
    p::<T3<fn(u8) -> u8, [fn(u8) -> u8; 2], (fn(u8) -> u8, &dyn Fn(u8) -> u8)>>();
    p::<Option<&'static (dyn Iterator<Item = W<u8>> + Send)>>();
    two::<W<W<W<W<u8>>>>, W<W<W<W<W<u8>>>>>>();
    p::<(u128, i128, (u128, (i128, (u128, (i128, W<(u128, i128)>)))))>();
    p::<(m1::m2::Deep, 日本::Ünï, alloc::collections::BTreeMap<u8, u8>, alloc::collections::BTreeMap<u8, u8>, m1::m2::Deep, 日本::Ünï, T3<alloc::collections::BTreeMap<u8, u8>, m1::m2::Deep, 日本::Ünï>)>();
    p::<T3<T3<T3<T3<u8, u8, u8>, T3<u8, u8, u8>, T3<u8, u8, u8>>, T3<T3<u8, u8, u8>, T3<u8, u8, u8>, T3<u8, u8, u8>>, u8>, T3<T3<T3<u8, u8, u8>, T3<u8, u8, u8>, T3<u8, u8, u8>>, u8, u8>, T3<u8, u8, u8>>>();
}
