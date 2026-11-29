fn f(a: i32, b: bool, c: Option<i32>) -> i32 {
    let x = (if b { 1 } else { 2 }) + 3;
    let y = (match c { Some(v) => v, None => 0 }) * 2;
    let z = (|| 4)();
    let w = { 5 } + 1;
    let s = (a + 1).pow(2);
    let r = (&a).clone();
    let m = (*&a).abs();
    x + y + z + w + s
}
