// edition: 2015
fn try() -> i32 { 1 }
fn async() -> i32 { 2 }
fn f() -> i32 { try() + async() }
