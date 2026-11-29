// edition:2021
#![feature(alloc_error_handler)]
#![no_std]
extern crate alloc;
#[alloc_error_handler]
fn oom(_layout: core::alloc::Layout) -> ! { loop {} }
