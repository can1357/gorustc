fn f() -> i32 {
    let mut i = 0;
    let x = loop {
        i += 1;
        if i == 10 { break i * 2; }
    };
    let y = 'l: loop { break 'l 5; };
    loop { break; }
    x + y
}
