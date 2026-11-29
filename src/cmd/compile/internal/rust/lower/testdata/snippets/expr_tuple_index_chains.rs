fn f(t: ((i32, (u8, char)), [i32; 2])) -> char {
    let a = (t.0).1.1;
    let b = t.0.1.1;
    let c = t.1[0];
    b
}
