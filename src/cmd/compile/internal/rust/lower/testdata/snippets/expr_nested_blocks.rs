fn f() -> i32 {
    let a = { { { 1 } } };
    let b = unsafe { { 2 } };
    let c = { let d = { 3 }; d };
    a + b + c
}
