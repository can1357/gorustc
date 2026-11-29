#![crate_type = "lib"]
#[inline(never)] pub fn g(x: u8) -> u8 { x }
pub fn sa() -> u8 { let a = g(5); let b = 7u8; let c = b + 100; a.wrapping_add(c) }
pub fn sa2(x: bool) -> u8 { let k = 3u8; if x { k * 2 } else { k - 1 } }
