#![feature(never_type)]
type N = !;
fn f() -> Result<i32, !> { Ok(1) }
