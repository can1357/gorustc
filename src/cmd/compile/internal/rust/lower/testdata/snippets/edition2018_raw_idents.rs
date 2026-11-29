// edition: 2018
fn r#try() -> i32 { 1 }
fn r#match(r#in: i32) -> i32 { r#in }
fn f() -> i32 { r#try() + r#match(1) }
