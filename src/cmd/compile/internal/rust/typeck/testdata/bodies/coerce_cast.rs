// The cast matrix: numeric, enum, bool/char, u8 to char, pointer to
// pointer and to/from addresses, fn to pointer/int, array refs to element
// pointers, and coercion casts.
pub enum Color {
    Red,
    Green = 5,
    Blue,
}
pub fn id(x: u8) -> u8 {
    x
}

pub fn numeric(x: i32, f: f64) -> f32 {
    let a = x as u8;
    let b = x as i64;
    let c = f as i32;
    let d = a as f64;
    f as f32
}

pub fn enum_cast(c: Color) -> i32 {
    c as i32
}

pub fn prim_int(b: bool, c: char) -> u32 {
    (b as u32) + (c as u32)
}

pub fn u8_char(x: u8) -> char {
    x as char
}

pub fn ptr_ptr(p: *const u8, q: *mut [u8], r: *const dyn Shape2) -> *const u16 {
    let a = q as *mut [i8];
    let b = q as *const u8;
    let c = r as *const ();
    p as *const u16
}
pub trait Shape2 {}

pub fn ptr_addr(p: *const u8) -> usize {
    let n = p as usize;
    let q = n as *mut i32;
    n
}

pub fn fn_casts() -> usize {
    let p = id as *const ();
    let f = id as fn(u8) -> u8;
    let n = f as usize;
    id as usize
}

pub fn array_ptr(a: &[u8; 4], m: &mut [i32; 2]) {
    let p = a as *const u8;
    let q = m as *mut i32;
    let r = m as *const i32;
}

pub fn coercion_casts(x: &mut i32, a: &[u8; 3]) {
    let p = x as *mut i32;
    let s = a as &[u8];
    let c = x as &i32;
}

pub fn infer_cast() -> u64 {
    let x = 3;
    let y = x as u64;
    y
}
