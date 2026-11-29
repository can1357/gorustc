fn f(a: fn(), b: fn(i32) -> i32, c: unsafe fn(u8), d: extern "C" fn(i32, ...) -> i32, e: unsafe extern "C" fn(x: i32, y: u8) -> u8, g: fn(_: i32), h: Option<fn(&str) -> bool>) {}
