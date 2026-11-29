// Modules, imports (single, renamed, glob, self/super), nested items in
// bodies, literal array lengths, statics, struct update syntax, tuple and
// unit structs, enum discriminants, references and raw pointers.
pub mod geo {
    pub const DIM: usize = 2;
    pub struct Point {
        pub coords: [i64; 2],
        pub tag: u8,
    }
    pub mod ops {
        use super::Point;
        pub fn origin() -> Point {
            Point { coords: [0; 2], tag: super::DIM as u8 }
        }
    }
}

use geo::ops::*;
use geo::Point as P;

pub struct Meters(pub f64);
pub struct Marker;

#[repr(u8)]
pub enum Level {
    Low = 1,
    High = 2 + 3,
}

pub static LIMIT: u32 = 10;

pub fn build() -> i64 {
    fn helper(p: &P) -> i64 {
        p.coords[0] + p.coords[1]
    }
    let base = origin();
    let p = P { tag: 7, ..base };
    let m = Meters(1.5);
    let _k = Marker;
    let raw: *const P = &p;
    let lvl = Level::High as u8;
    let arr: [u8; 3] = [lvl; 3];
    helper(&p) + m.0 as i64 + arr.len_hint() + LIMIT as i64
}

pub trait LenHint {
    fn len_hint(&self) -> i64;
}

impl<const N: usize> LenHint for [u8; N] {
    fn len_hint(&self) -> i64 {
        N as i64
    }
}
