// Incoherent impl without items: accepted with no attribute at all.
#![feature(rustc_attrs)]
#![crate_type = "lib"]
extern crate a;
impl a::S {}
