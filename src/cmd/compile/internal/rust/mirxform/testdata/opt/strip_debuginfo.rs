#![crate_type = "lib"]
#![no_std]
#[inline(never)] pub fn opaque<T>(x: T) -> T { x }
pub fn sd_tiny(x: u32, y: u32) -> u32 { let s = x + y; let t = s * 2; t }
pub fn sd_call(x: u32) -> u32 { let a = opaque(x); let b = a + 1; b }
pub fn sd_branch(c: bool, x: u32) -> u32 { let y = x + 1; if c { y } else { opaque(y) } }
