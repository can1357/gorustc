#![crate_type = "lib"]

#[inline(never)]
pub fn opaque<T>(x: T) -> T { x }

pub fn arith() -> u32 {
    let a = 3u32;
    let b = a * 7 + 1;
    let c = opaque(b);
    b + c
}

pub fn checked(x: u8) -> u8 {
    let a = 200u8;
    let b = a + 50;
    b ^ x
}

pub struct P { pub x: i32, pub y: i32 }

pub fn tuple_struct() -> i32 {
    let t = (1i32, 2i32);
    let p = P { x: t.0, y: t.1 + 5 };
    let q = p;
    opaque(q.x) + q.y
}

pub fn branch(c: bool) -> u32 {
    let x = if c { 4u32 } else { 4u32 };
    let y = if c { 1u32 } else { 2u32 };
    x * 2 + opaque(y)
}

pub fn enum_discr() -> u32 {
    let e = Some(5u32);
    match e { Some(v) => v + 1, None => 0 }
}

pub fn casts() -> (u8, f32, i64) {
    let a = 300i32;
    let b = a as u8;
    let c = a as f32;
    let d = (c * 2.0) as i64;
    (b, c, d)
}

pub fn slice_len() -> usize {
    let a = [1u8, 2, 3];
    let s: &[u8] = &a;
    let r: &[u8] = opaque(s);
    let b = [4u8, 5, 6, 7];
    let s2: &[u8] = &b;
    r.len() + s2.len()
}

pub fn loop_const(n: u32) -> u32 {
    let mut i = 0u32;
    let k = 10u32;
    while i < n { i = opaque(i) + 1; }
    i + k
}

pub fn pair_const() -> (u32, bool) {
    let a = 7u32;
    let p = (a, true);
    opaque(p)
}

pub fn index_const(a: [u32; 4]) -> u32 {
    let i = 2usize;
    a[i]
}

pub fn bitops(x: u32, b: bool) -> (u32, u32, bool) {
    let z = 0u32;
    let m = 0xffff_ffffu32;
    (x & z, x | m, b | true)
}
