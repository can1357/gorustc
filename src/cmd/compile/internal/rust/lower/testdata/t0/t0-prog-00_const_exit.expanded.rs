//@ exit: 42
#![feature(no_core, lang_items)]
#![no_core]
#![no_main]
#![allow(internal_features)]

#[lang = "pointee_sized"]
trait PointeeSized { }
#[lang = "meta_sized"]
trait MetaSized: PointeeSized { }
#[lang = "sized"]
trait Sized: MetaSized { }

#[link(name = "c")]
unsafe extern "C" { }

#[unsafe(no_mangle)]
pub extern "C" fn main() -> i32 { 42 }
