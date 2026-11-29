fn f((a, b): (i32, i32), [c, d]: [i32; 2], &e: &i32, mut g: i32, _: i32) -> i32 {
    g += 1;
    a + b + c + d + e + g
}
