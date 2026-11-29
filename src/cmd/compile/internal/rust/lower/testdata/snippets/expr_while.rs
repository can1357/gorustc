fn f(mut n: i32) -> i32 {
    let mut acc = 0;
    while n > 0 {
        acc += n;
        n -= 1;
    }
    'outer: while acc > 100 {
        while n < 10 {
            if n == 5 { break 'outer; }
            n += 1;
            continue;
        }
        continue 'outer;
    }
    acc
}
