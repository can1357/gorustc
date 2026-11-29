fn f(x: i32) -> i32 {
    let r = 'a: {
        if x > 0 { break 'a 1; }
        2
    };
    'b: {
        if x == 0 { break 'b; }
    }
    r
}
