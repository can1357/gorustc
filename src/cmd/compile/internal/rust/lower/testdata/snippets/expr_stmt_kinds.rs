fn f() -> i32 {
    ;
    let a;
    a = 1;
    let b: i32;
    b = 2;
    fn inner() -> i32 { 3 }
    struct Local;
    impl Local { fn m(&self) -> i32 { 4 } }
    1 + 2;
    { 5 };
    if true { 1 } else { 2 };
    a + b + inner() + Local.m()
}
