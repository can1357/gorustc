// Unit/tuple/struct literal inference, typed lets with coercions, and
// labeled breaks carrying values.
pub struct S { pub x: i64, pub y: (u8, bool) }
pub struct T2(pub u32, pub f64);
pub struct U;

pub fn literals() {
    let a = U;
    let b = T2(1, 2.0);
    let c = S { x: 1, y: (2, true) };
    let d = ((), (1,), [b.0; 2]);
}

pub fn typed_lets(r: &mut [u8; 3]) {
    let a: &[u8] = r;
    let b: &[u8; 3] = r;
    let c: *const [u8; 3] = r;
    let d: Option<&u8> = Option::None;
}

pub fn labeled_breaks(c: bool) -> u16 {
    let v = 'outer: loop {
        loop {
            if c { break 'outer 1; }
            break 'outer 2;
        }
    };
    let w = 'blk: {
        if c { break 'blk 10; }
        20
    };
    v + w
}

pub fn while_and_loop_break() -> i32 {
    let mut i = 0;
    while i < 10 { i += 1; }
    let x = loop { break i; };
    x
}
