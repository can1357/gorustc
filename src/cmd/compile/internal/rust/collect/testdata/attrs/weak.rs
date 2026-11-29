// Probe: weak lang items get fixed symbols (`nm`).
#![no_std]
#![feature(lang_items)]
#![allow(internal_features)]

#[panic_handler]
fn ph(_: &core::panic::PanicInfo) -> ! { loop {} }

#[lang = "eh_personality"]
fn pers() {}
