fn f(a: usize, b: usize, s: &[u8]) {
    let r1 = ..;
    let r2 = a..;
    let r3 = ..b;
    let r4 = a..b;
    let r5 = a..=b;
    let r6 = ..=b;
    let x = &s[1..];
    let y = &s[..2];
    let z = &s[a..=b];
    let w = (a + 1)..(b - 1);
}
