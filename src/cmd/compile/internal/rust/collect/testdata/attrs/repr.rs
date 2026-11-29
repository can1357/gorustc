// Probe: size and alignment of types with #[repr] attributes.
// Each type name matches a case of reprCases in attrs_test.go.
#![allow(dead_code)]
use std::mem::{align_of, size_of};

#[repr(C)] struct ReprC { a: u8, b: u32, c: u16 }
#[repr(C, packed)] struct ReprCPacked { a: u8, b: u32, c: u16 }
#[repr(C, packed(2))] struct ReprCPacked2 { a: u8, b: u32, c: u16 }
#[repr(C)] #[repr(packed(1))] struct ReprCSepPacked1 { a: u8, b: u32, c: u16 }
#[repr(C, align(16))] struct ReprCAlign16 { a: u8, b: u32, c: u16 }
#[repr(C, align(8), align(16))] struct ReprCAlignMax { a: u8, b: u32, c: u16 }
#[repr(C)] #[repr(align(32))] #[repr(align(4))] struct ReprCSepAlign { a: u8, b: u32, c: u16 }
#[repr(align(2), C)] struct ReprAlign2C { a: u8, b: u32, c: u16 }
#[repr(transparent)] struct ReprTransparent { x: u32 }
#[repr(u8)] enum ReprU8 { A, B }
#[repr(i16)] enum ReprI16 { A, B }
#[repr(u32)] enum ReprU32 { A, B }
#[repr(i64)] enum ReprI64 { A, B }
#[repr(u128)] enum ReprU128 { A, B }
#[repr(isize)] enum ReprIsize { A, B }
#[repr(usize)] enum ReprUsize { A, B }
#[repr(C)] enum ReprCEnum { A, B }
#[repr(u8)] #[repr(C)] enum ReprCU8Data { A(u8), B }
#[repr(u16, align(8))] enum ReprU16Align8 { A, B }
#[repr(u8)] enum ReprU8Data { A(u32), B }
#[repr(C, u16)] enum ReprCU16Data { A(u32), B }

macro_rules! show {
    ($($t:ident),*) => { $( println!("{} {} {}", stringify!($t), size_of::<$t>(), align_of::<$t>()); )* };
}

fn main() {
    show!(ReprC, ReprCPacked, ReprCPacked2, ReprCSepPacked1, ReprCAlign16, ReprCAlignMax, ReprCSepAlign,
          ReprAlign2C, ReprTransparent, ReprU8, ReprI16, ReprU32, ReprI64, ReprU128, ReprIsize, ReprUsize,
          ReprCEnum, ReprCU8Data, ReprU16Align8, ReprU8Data, ReprCU16Data);
}
