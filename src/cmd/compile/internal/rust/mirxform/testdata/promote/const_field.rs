pub struct P { pub a: i32, pub b: i32 }
pub const C: P = P { a: 1, b: 2 };
pub fn field() -> &'static i32 { &C.b }
pub fn whole() -> &'static P { &C }
