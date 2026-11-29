// Dyn compatibility of traits; expected output: dyncompat.out (traits the
// real rustc reports as not dyn compatible when used as `dyn T`).
#![feature(rustc_attrs)]
#![allow(dead_code, internal_features)]
use std::pin::Pin;
use std::rc::Rc;

trait Peq<R: ?Sized> {}
trait Other { type X; }
trait Super { type X; fn s(&self) {} }

trait T1 {}
trait T2 { fn f(&self); fn g(&mut self) {} }
trait T3 { fn new() -> u8; }
trait T4 { fn new() -> Self where Self: Sized; fn f(&self); }
trait T5 { fn f<T>(&self, t: T); }
trait T6 { fn f<T>(&self, t: T) where Self: Sized; fn g(&self); }
trait T7 { fn f(&self) -> Self; }
trait T8 { fn f(&self) -> Self where Self: Sized; }
trait T9 { fn f(&self, x: Self); }
trait T10 { fn f(&self) -> Box<Self>; }
trait T11 { type Item; fn f(&self) -> Self::Item; }
trait T12 { fn f(&self) -> <Self as Other>::X where Self: Other; }
trait T13: Super { fn f(&self) -> Self::X; }
trait T14: Sized { fn f(&self); }
trait T15: Clone {}
trait T16: Peq<Self> {}
trait T17 { const C: u8; }
trait T18 { type A<T>; }
trait T19 { type A<T> where Self: Sized; }
trait T20 { type A: Peq<Self>; }
trait T21 { fn f(self: Box<Self>); }
trait T22 { fn f(self: Rc<Self>); }
trait T23 { fn f(self: Pin<&mut Self>); }
trait T24 { fn f(self: Box<Box<Self>>); }
trait T25 { fn f(self); }
trait T26 { async fn f(&self); }
trait T27 { fn f(&self) where Self: Peq<u8>; }
trait T28 { fn f(&self) where Self: Send; }
#[rustc_dyn_incompatible_trait]
trait T29 { fn f(&self); }
trait T30: T3 {}
trait T31: T2 + T1 { fn h(&self); }
trait T32 { fn f(&self, x: Vec<Self>) where Self: Sized; fn g(&self, x: &Self); }
trait T33 { fn f(&self) -> &Self; }
trait T34 { fn f<const N: usize>(&self); }
trait T35 { type Out: Copy; fn f(&self) -> Self::Out; }
trait T36 { type A where Self: Sized; fn f(&self); }
trait T37<T> { fn f(&self, t: T) -> T; }
trait T38: Peq<Self::X> { type X; }
trait T39: Fn(u8) -> u8 {}
trait T40 where Self: Sized {}
trait T41 { fn f(&self) where u8: Peq<Self>; }
trait T42: Iterator<Item = Self> {}
trait T43 { fn f(&self, x: fn(Self)); }
trait T44: Super<X = u8> { fn g(&self) -> <Self as Super>::X; }
trait T45 { fn f(&self) -> Box<dyn Fn(u8) -> Self>; }
trait T46 { fn f(&self, x: &dyn T1); fn g(&self) -> (u8, u16); }

fn u1(_: &dyn T1) {}
fn u2(_: &dyn T2) {}
fn u3(_: &dyn T3) {}
fn u4(_: &dyn T4) {}
fn u5(_: &dyn T5) {}
fn u6(_: &dyn T6) {}
fn u7(_: &dyn T7) {}
fn u8_(_: &dyn T8) {}
fn u9(_: &dyn T9) {}
fn u10(_: &dyn T10) {}
fn u11(_: &dyn T11<Item = u8>) {}
fn u12(_: &dyn T12) {}
fn u13(_: &dyn T13<X = u8>) {}
fn u14(_: &dyn T14) {}
fn u15(_: &dyn T15) {}
fn u16_(_: &dyn T16) {}
fn u17(_: &dyn T17) {}
fn u18(_: &dyn T18) {}
fn u19(_: &dyn T19) {}
fn u20(_: &dyn T20<A = u8>) {}
fn u21(_: &dyn T21) {}
fn u22(_: &dyn T22) {}
fn u23(_: &dyn T23) {}
fn u24(_: &dyn T24) {}
fn u25(_: &dyn T25) {}
fn u26(_: &dyn T26) {}
fn u27(_: &dyn T27) {}
fn u28(_: &dyn T28) {}
fn u29(_: &dyn T29) {}
fn u30(_: &dyn T30) {}
fn u31(_: &dyn T31) {}
fn u32_(_: &dyn T32) {}
fn u33(_: &dyn T33) {}
fn u34(_: &dyn T34) {}
fn u35(_: &dyn T35<Out = u8>) {}
fn u36(_: &dyn T36) {}
fn u37(_: &dyn T37<u8>) {}
fn u38(_: &dyn T38<X = u8>) {}
fn u39(_: &dyn T39) {}
fn u40(_: &dyn T40) {}
fn u41(_: &dyn T41) {}
fn u42(_: &dyn T42<Item = u8>) {}
fn u43(_: &dyn T43) {}
fn u44(_: &dyn T44) {}
fn u45(_: &dyn T45) {}
fn u46(_: &dyn T46) {}
