pub fn div() -> &'static i32 { &(10 / 3) }
pub fn div_arg(x: i32) -> i32 { let r = &(x / 3); *r }
