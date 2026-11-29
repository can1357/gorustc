const fn a() -> i32 { 1 }
unsafe fn b() {}
extern "C" fn c(x: i32) -> i32 { x }
pub extern "system" fn d() {}
const unsafe fn e() {}
async unsafe fn g() {}
unsafe extern "C" fn h() {}
extern "Rust" fn i() {}
pub(crate) fn j() {}
