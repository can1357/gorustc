fn f(a: i32, b: i32, c: i32) -> i32 {
    let x = a + b * c;
    let y = (a + b) * c;
    let z = a - (b - c);
    let w = a - b - c;
    let v = a / b % c;
    let u = (a & b) | c ^ a;
    let t = a << 2 >> 1;
    let s = a == b;
    let r = (a < b) == (b < c);
    let q = a != b && b <= c || a >= c;
    let p = !(a > b);
    x + y + z + w + v + u + t
}
