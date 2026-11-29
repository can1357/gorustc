//@ std
//@ run: 42
#![allow(unused, dead_code, non_camel_case_types)]

pub trait Tr<P> {
    const C: usize;
    type Out;
    fn m(&self, p: /*@tp*/P) -> /*@tself*/Self::Out;
    fn d(&self) -> usize { /*@tsc*/Self::C + /*@tcc*/<Self as /*@ttr*/Tr<P>>::C }
}

pub struct S<T>(T);

impl<T: Clone> Tr<u8> for S<T> {
    const C: usize = 1;
    type Out = /*@it*/T;
    fn m(&self, p: u8) -> T { let s: /*@iself*/Self = /*@ictor*/Self(self.0.clone()); s.0 }
}

impl<T> S<T> {
    fn new(t: /*@inht*/T) -> Self { /*@sctor*/S(t) }
    fn nested() -> usize {
        fn inner<T>() -> usize { std::mem::size_of::</*@innt*/T>() }
        struct Local;
        impl Local { const fn get() -> usize { 3 } }
        impl Tr<i8> for Local {
            const C: usize = /*@lget*/Local::get();
            type Out = ();
            fn m(&self, p: i8) {}
        }
        inner::<u8>() + /*@lc*/<Local as Tr<i8>>::C
    }
}

mod outer {
    pub fn f() -> usize {
        let x = {
            mod deep { pub fn g() -> usize { /*@dsup*/super::h() } }
            fn h2() -> usize { 1 }
            /*@deep*/deep::g() + h2()
        };
        x
    }
    pub fn h() -> usize { 5 }
}

fn items_in_closure() -> usize {
    let c = || {
        fn in_closure() -> usize { 6 }
        /*@icl*/in_closure()
    };
    c()
}

fn items_in_const_block() -> usize {
    const {
        const fn in_const() -> usize { 7 }
        /*@icb*/in_const()
    }
}

#[repr(u8)]
enum Discr { A = /*@dsc*/D0, B = { const X: u8 = 3; /*@dsx*/X } }
const D0: u8 = 1;

struct Arr<const N: usize>([u8; N]);
fn anon_in_types() -> usize {
    struct Inner { a: [u8; /*@ain*/LEN] }
    const LEN: usize = 4;
    std::mem::size_of::<Inner>()
}

fn generic_const<const M: usize>() -> usize {
    let a: Arr</*@gm*/M> = Arr([0; /*@gmr*/M]);
    let b = /*@ic*/const { /*@icm*/M + 1 };
    b - 1
}

trait WithGen<A> {
    fn uses_a(&self, a: /*@wga*/A) -> /*@wgs*/Self where Self: Sized;
}

impl<'a> WithGen<&'a str> for String {
    fn uses_a(&self, a: &'a str) -> Self { /*@wgss*/Self::from(a) }
}

fn qualified() -> usize {
    let v = </*@qv*/Vec<u8> as /*@qd*/Default>::default();
    let n = <S<u8> as Tr<u8>>::C;
    /*@qn*/</*@qs*/S<u8>>::new(1);
    v.len() + n
}

fn main() {
    let s = S::new(1u8);
    let total = s.d() + S::<u8>::nested() + outer::f() + items_in_closure() + items_in_const_block()
        + anon_in_types() + generic_const::<2>() + qualified() + Discr::B as usize;
    println!("{}", total + 7);
}

//~ tp: main::Tr::P
//~ tself: SelfTyParam main::Tr +1
//~ tsc: SelfTyParam main::Tr +1
//~ ttr: main::Tr
//~ tcc: main::Tr::C
//~ it: main::{impl#0}::T
//~ iself: SelfTyAlias main::{impl#0}
//~ ictor: SelfCtor main::{impl#0}
//~ inht: main::{impl#1}::T
//~ sctor: main::S::{constructor#0}
//~ innt: main::{impl#1}::nested::inner::T
//~ lget: main::{impl#1}::nested::Local +1
//~ lc: main::Tr::C
//~ dsup: main::outer::h
//~ deep: main::outer::f::deep::g
//~ icl: main::items_in_closure::{closure#0}::in_closure
//~ icb: main::items_in_const_block::{constant#0}::in_const
//~ dsc: main::D0
//~ dsx: main::Discr::B::{constant#0}::X
//~ ain: main::anon_in_types::LEN
//~ gm: main::generic_const::M
//~ gmr: main::generic_const::M
//~ icm: main::generic_const::M
//~ wga: main::WithGen::A
//~ wgs: SelfTyParam main::WithGen
//~ wgss: SelfTyAlias main::{impl#2} +1
//~ qv: alloc::vec::Vec
//~ qd: core::default::Default
//~ qn: main +1
//~ qs: main::S
