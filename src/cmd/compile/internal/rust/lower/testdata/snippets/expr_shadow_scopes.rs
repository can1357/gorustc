fn f(x: i32) -> i32 {
    let x = x + 1;
    let x = { let x = x * 2; x };
    {
        let y = x;
    }
    x
}
