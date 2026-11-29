#![feature(no_core, lang_items)]
#![no_core]
#![allow(internal_features, unused, non_upper_case_globals, non_snake_case)]
#[lang = "pointee_sized"]
pub trait PointeeSized {}
#[lang = "meta_sized"]
pub trait MetaSized: PointeeSized {}
#[lang = "sized"]
pub trait Sized: MetaSized {}
#[lang = "copy"]
pub trait Copy {}
#[lang = "legacy_receiver"]
pub trait LegacyReceiver {}
impl<T: PointeeSized> LegacyReceiver for &T {}
#[lang = "eq"]
pub trait PartialEq<Rhs: PointeeSized = Self>: PointeeSized {
    fn eq(&self, other: &Rhs) -> bool;
}
impl PartialEq for i32 { fn eq(&self, other: &i32) -> bool { loop {} } }
#[lang = "structural_peq"]
pub trait StructuralPartialEq {}

pub mod m {
    pub fn f() -> i32 { 1 }
    pub struct S;
    pub struct T(pub i32);
    pub const C: i32 = 3;
    pub mod inner { pub fn g() {} }
}

use m::S;

pub fn locals(/*@x*/x: i32) -> i32 {
    let /*@y*/y = /*@x1*/x;
    let /*@y2*/y = /*@yuse*/y;
    /*@f1*/m::f();
    /*@g1*/m::inner::g();
    /*@g2*/self::m::inner::g();
    /*@g3*/crate::m::inner::g();
    let /*@s*/S = /*@s2*/S;
    let /*@t*/m::T(/*@tb*/z) = /*@t2*/m::T(1);
    /*@zuse*/z;
    /*@y3*/y
}

pub fn shadow_item() -> i32 {
    /*@fi1*/fi();
    let /*@fl*/fi = 5;
    fn fi() -> i32 { 3 }
    /*@fi2*/fi
}

pub fn patterns(v: i32) -> i32 {
    match v {
        /*@c1*/m::C => 0,
        /*@orx*/q | /*@ory*/q => /*@quse*/q,
    }
}

pub fn generics</*@T*/T: /*@cp*/Copy, const /*@N*/N: usize>(t: /*@tu*/T) -> [/*@tt*/T; /*@nu*/N] {
    loop {}
}

pub fn labels() {
    /*@la*/'a: loop {
        /*@lb*/'b: loop {
            /*@br1*/break 'a;
        }
    }
    let _ = /*@blk*/'c: {
        /*@br2*/break 'c 1
    };
}

pub struct W<U> { pub u: /*@wu*/U, pub s: /*@wself*/Option2<i32> }
pub struct Option2<V>(V);

impl<U> W<U> {
    pub fn new(u: U) -> /*@selfty*/Self { loop {} }
    pub fn me(self) -> /*@selfty2*/Self { loop {} }
}

pub struct Unit;
impl Unit {
    pub fn ctor() -> Unit { /*@selfctor*/Self }
}

//~ y: local@y
//~ x1: local@x
//~ yuse: local@y
//~ y3: local@y2
//~ f1: main::m::f
//~ g1: main::m::inner::g
//~ g2: main::m::inner::g
//~ g3: main::m::inner::g
//~ s: main::m::S::{constructor#0}
//~ s2: main::m::S::{constructor#0}
//~ t: main::m::T::{constructor#0}
//~ tb: local@tb
//~ t2: main::m::T::{constructor#0}
//~ zuse: local@tb
//~ fi1: main::shadow_item::fi
//~ fl: local@fl
//~ fi2: local@fl
//~ c1: main::m::C
//~ orx: local@orx
//~ ory: local@orx
//~ quse: local@orx
//~ T: main::generics::T
//~ cp: main::Copy
//~ N: main::generics::N
//~ tu: main::generics::T
//~ tt: main::generics::T
//~ nu: main::generics::N
//~ br1: label@la
//~ br2: label@blk
//~ wu: main::W::U
//~ wself: main::Option2
//~ selfty: SelfTyAlias main::{impl#2}
//~ selfty2: SelfTyAlias main::{impl#2}
//~ selfctor: SelfCtor main::{impl#3}
