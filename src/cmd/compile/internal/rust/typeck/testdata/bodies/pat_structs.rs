// Struct, tuple-struct and tuple patterns: `..` at every position, field
// shorthand and renaming, struct-like and tuple-like enum variants, unit
// structs and constants as patterns.
pub struct P3 {
    pub x: u8,
    pub y: u16,
    pub z: u32,
}

pub struct T4(pub u8, pub u16, pub u32, pub u64);

pub struct Unit;

pub enum Msg {
    Quit,
    Move { x: i32, y: i32 },
    Write(u32, u8),
}

pub const LIMIT: u32 = 7;

pub fn struct_rest(p: P3) -> u32 {
    let P3 { z, .. } = p;
    z
}

pub fn struct_rename(p: &P3) -> u16 {
    let P3 { y: yy, x: _, z: _ } = p;
    *yy
}

pub fn tuple_struct_rest(t: T4) -> u64 {
    let T4(a, .., d) = t;
    (a as u64) + d
}

pub fn tuple_struct_rest_front(t: &T4) -> u64 {
    let T4(.., c, d) = t;
    (*c as u64) + *d
}

pub fn tuple_rest(t: (u8, u16, u32, u64)) -> u32 {
    let (_, .., c, _) = t;
    c
}

pub fn tuple_rest_end(t: &(u8, u16, u32)) -> u8 {
    let (a, ..) = t;
    *a
}

pub fn variants(m: &Msg) -> i32 {
    match m {
        Msg::Quit => 0,
        Msg::Move { x, .. } => *x,
        Msg::Write(n, _) => *n as i32,
    }
}

pub fn unit_and_const(u: Unit, n: u32) -> bool {
    let Unit = u;
    match n {
        LIMIT => true,
        _ => false,
    }
}

pub fn nested(o: Option<(P3, T4)>) -> u64 {
    match o {
        Some((P3 { x, .. }, T4(_, _, _, w))) => (x as u64) + w,
        None => 0,
    }
}
