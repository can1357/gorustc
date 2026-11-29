mod m { pub mod n { pub fn f() {} pub fn g() {} pub struct S; } pub fn h() {} }
use m::n::f;
use m::n::g as gg;
use m::n::*;
use m::{h, n::{self, S}};
use self::m::h as hh;
use crate::m::n::S as S2;
use std::fmt::{self, Debug, Display as D};
use std::collections::HashMap;
fn x() { f(); gg(); h(); hh(); }
