pub const fn f() -> i32 { 3 }
pub const X: &i32 = &f();
pub fn g() -> i32 { let r = &f(); *r }
