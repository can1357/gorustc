// Builtin binary and unary operators: arithmetic with inference of the
// operand types from each other, shifts with mixed integer types,
// comparisons, lazy boolean operators, compound assignment, negation and
// `!`, one level of references on builtin operands.
pub fn arith(a: u32, b: u32) -> u32 {
    let c = a + b * 2 - 1;
    let d = c / 3 % 7;
    d ^ (a & b) | 1
}

pub fn shifts(x: u64, n: u8) -> u64 {
    let y = x << n;
    let z = 1u16 << 3u64;
    y >> (z as u32)
}

pub fn infer_from_rhs() -> i64 {
    let a = 3;
    let b: i64 = 4;
    a + b
}

pub fn floats(x: f32) -> f32 {
    let y = 2.0 * x;
    -y + 0.5
}

pub fn compare(a: i8, b: i8, c: char) -> bool {
    a < b && b >= 0 || c == 'x' && !(a != b)
}

pub fn assign_ops(mut n: u32, m: u32) -> u32 {
    n += m;
    n -= 1;
    n *= 2;
    n <<= 1;
    n >>= 1u8;
    n |= m;
    n
}

pub fn ref_operands(a: &f64, b: f64) -> f64 {
    b + a + *a
}

pub fn neg_not(x: i32, b: bool) -> (i32, bool, i32) {
    (-x, !b, !x)
}

pub fn bool_bitwise(a: bool, b: bool) -> bool {
    (a & b) | (a ^ b)
}
