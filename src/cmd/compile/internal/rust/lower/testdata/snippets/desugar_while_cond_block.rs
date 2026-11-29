fn f(mut n: i32) {
    while { n -= 1; n > 0 } {}
    while (n < 10) { n += 1; }
}
