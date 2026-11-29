#![feature(unsafe_binders, type_ascription, super_let, const_closures, const_trait_impl, closure_lifetime_binder, field_projections)]
use std::unsafe_binder::{wrap_binder, unwrap_binder};
use std::field::field_of;
struct P { a: u8 }
fn f(x: &i32) {
    let b: unsafe<'a> &'a i32 = unsafe { wrap_binder!(x) };
    let c: &i32 = unsafe { unwrap_binder!(b) };
    let d = type_ascribe!(1, i32);
    let e = { super let s = 1; &s };
    let g = const || 1;
    let h = for<'a> |x: &'a u8| -> &'a u8 { x };
}
type F = field_of!(P, a);
