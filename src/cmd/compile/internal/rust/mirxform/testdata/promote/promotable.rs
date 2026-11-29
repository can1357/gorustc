#![feature(staged_api, rustc_attrs)]
#![stable(feature = "x", since = "1.0.0")]
#[rustc_promotable]
#[rustc_const_stable(feature = "x", since = "1.0.0")]
#[stable(feature = "x", since = "1.0.0")]
pub const fn p() -> i32 { 3 }
#[stable(feature = "x", since = "1.0.0")]
pub fn g() -> &'static i32 { &p() }
