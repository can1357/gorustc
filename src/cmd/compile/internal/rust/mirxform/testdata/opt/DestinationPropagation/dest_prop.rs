#![crate_type = "lib"]

#[inline(never)]
pub fn id(x: [u64; 4]) -> [u64; 4] { x }

#[inline(never)]
pub fn make() -> [u64; 4] { [1, 2, 3, 4] }

#[inline(never)]
pub fn opaque<T>(x: T) -> T { x }

// A copy into the return place.
pub fn ret_copy(a: [u64; 4], b: bool) -> [u64; 4] {
    let x = if b { a } else { [0; 4] };
    let y = x;
    y
}

// Call destinations.
pub fn call_dest(n: u64) -> u64 {
    let mut a = opaque(n);
    while a < 10 {
        let b = opaque(a);
        a = b;
    }
    a
}

// Locals live across a loop conflict.
pub fn loop_conflict(n: usize) -> [u64; 4] {
    let mut acc = make();
    let mut i = 0;
    while i < n {
        let t = acc;
        acc = id(t);
        let u = acc;
        opaque(u);
        i += 1;
    }
    acc
}

// Borrowed locals are refused.
pub fn borrowed(a: [u64; 4]) -> [u64; 4] {
    let x = a;
    let r = &x;
    opaque(r);
    let y = x;
    y
}

// Swap-like copies between temps.
pub fn swap_temps(a: u64, b: u64) -> (u64, u64) {
    let mut x = a;
    let mut y = b;
    let t = x;
    x = y;
    y = t;
    (opaque(x), y)
}
