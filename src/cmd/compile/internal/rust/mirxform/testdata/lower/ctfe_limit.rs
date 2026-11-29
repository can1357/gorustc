pub const fn sum(n: u32) -> u32 {
    let mut i = 0;
    let mut s = 0;
    while i < n {
        s = add(s, i);
        i += 1;
    }
    s
}
pub const fn add(a: u32, b: u32) -> u32 { a.wrapping_add(b) }
pub const fn nested(n: u32) -> u32 {
    let mut i = 0;
    let mut s = 0;
    loop {
        if i >= n { break; }
        let mut j = 0;
        while j < i { s += 1; j += 1; }
        i += 1;
    }
    s
}
