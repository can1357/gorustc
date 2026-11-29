// Remaining pattern positions and path patterns: union field patterns,
// associated and free constants (incl. as range ends), `Self` unit-struct
// patterns, for-loop and closure-parameter patterns, `let ref`, and `let`
// with a type annotation through a reference.
pub union U {
    pub a: u32,
    pub b: f32,
}

pub struct Unit;

pub struct K;

impl K {
    pub const ONE: u8 = 1;
}

pub const LO: i64 = -5;
pub const HI: i64 = 5;

impl Unit {
    pub fn is_unit(self) -> bool {
        let Self = self;
        true
    }
}

pub fn union_pat(u: U) -> u32 {
    unsafe {
        let U { a } = u;
        a
    }
}

pub fn assoc_const(x: u8) -> bool {
    match x {
        K::ONE => true,
        _ => false,
    }
}

pub fn const_range(x: i64) -> bool {
    match x {
        LO..=HI => true,
        _ => false,
    }
}

pub fn for_pattern(n: u32) -> u32 {
    let mut s = 0;
    for i in 0..n {
        let (a, b) = (i, i + 1);
        s += a * b;
    }
    s
}

pub fn closure_params() -> u32 {
    let f = |(a, b): (u32, u32), &c: &u32| a + b + c;
    f((1, 2), &3)
}

pub fn let_ref(x: (u32, u64)) -> u64 {
    let ref r = x;
    r.1
}

pub fn annotated(r: &(u8, u16)) -> u16 {
    let (a, b): &(u8, u16) = r;
    (*a as u16) + *b
}
