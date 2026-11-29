#![feature(pattern_types, pattern_type_macro)]
use std::pat::pattern_type;
type Percent = pattern_type!(u32 is 0..=100);
type NonZ = pattern_type!(i8 is 1..);
