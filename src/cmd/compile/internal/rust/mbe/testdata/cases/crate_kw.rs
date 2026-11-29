// edition:2018
#![feature(trace_macros)]
trace_macros!(true);

pub mod helpers { pub fn f() {} pub struct S; }

#[macro_export]
macro_rules! ck_path { () => { $crate::helpers::f() }; }
fn c1() { ck_path!(); }

#[macro_export]
macro_rules! ck_use { () => { use $crate::helpers::S as Imported; }; }
ck_use!();

#[macro_export]
macro_rules! ck_inner_call { ($e:expr) => { $crate::ck_target!($e) }; }
#[macro_export]
macro_rules! ck_target { ($e:expr) => { ($e, $crate::helpers::S) }; }
fn c2() { let _ = ck_inner_call!(1); }

macro_rules! ck_matcher_dollar_crate {
    ($crate) => { const MATCHED_DOLLAR_CRATE: () = (); };
    ($($t:tt)*) => { const OTHER: () = (); };
}
macro_rules! ck_forward { () => { ck_matcher_dollar_crate!($crate); }; }
ck_forward!();
ck_matcher_dollar_crate!(crate);

macro_rules! ck_raw_crate { ($i:ident) => { const R: () = (); }; ($t:tt) => { const T: () = (); }; }
ck_raw_crate!(crate);

macro_rules! ck_ty { () => { type T = $crate::helpers::S; }; }
ck_ty!();

macro_rules! ck_in_pat { () => { fn p(x: X) { match x { $crate::E::A => {} _ => {} } } }; }
ck_in_pat!();

macro_rules! ck_stringify { () => { const S: &str = stringify!($crate); }; }
ck_stringify!();
