// rustc: skip (needs hidden types from typeck; expectations derived from
// rustc's rules: RPITIT synthesized associated types, TAIT/ATPIT bounds).

pub fn loop_forever<T>() -> T {
    loop_forever()
}

pub struct It<T>(T);
impl<T> Iterator for It<T> {
    type Item = T;
    fn next(&mut self) -> Option<T> {
        loop_forever()
    }
}
impl<T> Clone for It<T> {}

pub trait Rp {
    fn f(&self) -> impl Debug;
    fn g<T: Copy>(&self, t: T) -> impl Iterator<Item = T> + Clone;
    fn h() -> u8;
}
//~ assoc Rp: fn f (method); type  rpitit(Rp::f Rp::f::{opaque#0}); fn g (method); type  rpitit(Rp::g Rp::g::{opaque#0}); fn h
//~ fn_sig Rp::f: fn(&Self) -> impl Debug
//~ fn_sig Rp::g: fn(&Self, T) -> impl Iterator<Item = T> + Clone
//~ generics Rp::g::{anon_assoc#0}: parent=Rp has_self=true [T]
//~ item_bounds Rp::f::{anon_assoc#0}: TraitClause(<impl Debug as Debug>, polarity:Positive); TraitClause(<impl Debug as MetaSized>, polarity:Positive); TraitClause(<impl Debug as Sized>, polarity:Positive)
//~ defaultness Rp::f::{anon_assoc#0}: default

impl Rp for u8 {
    fn f(&self) -> impl Debug {
        1
    }
    fn g<T: Copy>(&self, t: T) -> It<T> {
        loop_forever()
    }
    fn h() -> u8 {
        0
    }
}
//~ assoc {impl#7}: fn f (method) impls Rp::f; type  impls Rp::f::{anon_assoc#0} rpitit({impl#7}::f); fn g (method) impls Rp::g; type  impls Rp::g::{anon_assoc#0} rpitit({impl#7}::g); fn h impls Rp::h
//~ type_of {impl#7}::f::{anon_assoc#0}: impl Debug
//~ type_of {impl#7}::g::{anon_assoc#0}: It<T>
//~ generics {impl#7}::g::{anon_assoc#0}: parent={impl#7} has_self=false [T]
//~ defaultness {impl#7}::f::{anon_assoc#0}: final

pub type Tait = impl Iterator<Item = u8>;
//~ explicit_item_bounds Tait::{opaque#0}: TraitClause(<Tait as Sized>, polarity:Positive); TraitClause(<Tait as Iterator>, polarity:Positive); ProjectionClause(Alias { kind: ProjectionTy { def_id: Iterator::Item }, args: [Alias(Alias { kind: Opaque { def_id: Tait::{opaque#0} }, args: [], .. })], .. }, Term::Ty(u8))

#[define_opaque(Tait)]
pub fn make() -> Tait {
    loop_forever::<It<u8>>()
}
//~ defined_by make: Tait::{opaque#0}

pub fn ret(t: u8) -> impl Clone {
    let c = |x: u8| x;
    let k = const { 1 };
    t
}
//~ defined_by ret: ret::{opaque#0}
//~ nested_bodies ret: ret::{closure#0}; ret::{constant#0}

pub trait WithAssoc {
    type Out;
}
impl WithAssoc for u16 {
    type Out = impl Debug;
}
//~ explicit_item_bounds {impl#8}::Out::{opaque#0}: TraitClause(<<u16 as WithAssoc>::Out as Sized>, polarity:Positive); TraitClause(<<u16 as WithAssoc>::Out as Debug>, polarity:Positive)
//~ type_of {impl#8}::Out: <u16 as WithAssoc>::Out
