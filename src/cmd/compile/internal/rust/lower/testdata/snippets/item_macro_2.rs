#![feature(decl_macro)]
pub macro m($x:expr) { $x + 1 }
macro n { () => { 1 }, ($e:expr) => { $e } }
fn f() -> i32 { m!(1) }
