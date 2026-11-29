mod m { pub mod a { pub mod b { pub fn c() {} pub fn d() {} } pub fn e() {} } }
use m::{a::{b::{c, d}, e}, a::b::c as cc};
use m::a::{self as aa, b};
use ::std::mem;
use std::{};
