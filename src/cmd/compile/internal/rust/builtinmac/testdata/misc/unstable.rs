// edition:2024
#![feature(pattern_types, pattern_type_macro, type_alias_impl_trait, iter_macro, gen_blocks, yield_expr)]
use std::pat::pattern_type;

pub type NonZero = pattern_type!(u32 is 1..);
pub type Small = pattern_type!(i8 is -10..=10);
pub type Either = pattern_type!(u8 is 0..=3 | 10..);
pub type Paren = pattern_type!(u16 is (..=7));

include!("inc_items.txt");

pub fn incl() -> i32 { include!("inc_expr.txt") }

pub type Opaque = impl Sized;
#[define_opaque(Opaque)]
pub fn make() -> Opaque { 1u8 }

pub fn gen_it() {
    let _g = std::iter::iter!(|| { yield 1; yield 2; });
}
