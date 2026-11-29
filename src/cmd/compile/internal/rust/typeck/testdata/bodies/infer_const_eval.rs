// Array lengths and repeat counts that need const evaluation: const item
// paths, const expressions, associated consts and const params (repeat
// counts naming a const item inside a generic body are not covered yet).
pub const N: usize = 3;
pub const M: usize = N * 2 - 1;

pub trait HasLen {
    const LEN: usize;
}

pub struct Pair;
impl HasLen for Pair {
    const LEN: usize = 2;
}

pub struct Holder<T> {
    pub items: [T; N],
}

impl Holder<bool> {
    pub fn fill(x: bool) -> Self {
        Holder { items: [x; N] }
    }
}

impl Pair {
    pub fn zeros() -> [u16; <Pair as HasLen>::LEN] {
        [0; Self::LEN]
    }
}

pub fn lengths(x: i32) -> usize {
    let a = [x; N];
    let b = [0u8; 2 + 1];
    let c: [u8; M] = [1; M];
    let d: [i64; N + 1] = [7; 4];
    let h = Holder::fill(true);
    let e = [a, [x; 3]];
    a.len_of() + b.len_of() + c.len_of() + d.len_of() + h.items.len_of() + e.len_of()
}

pub fn generic_len<const K: usize>(v: [u8; K]) -> [u8; K] {
    let copy = [v[0]; K];
    copy
}

pub fn call_generic() -> [u8; 2] {
    generic_len([1, 2])
}

pub trait LenOf {
    fn len_of(&self) -> usize;
}

impl<T, const L: usize> LenOf for [T; L] {
    fn len_of(&self) -> usize {
        L
    }
}
