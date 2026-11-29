// edition:2021
#![feature(extern_item_impls)]

#[eii(eii1)]
pub fn decl1(x: u64) { let _ = x; }

#[eii]
pub fn decl2(x: u64) -> u64;

#[unsafe_eii(eii3)]
/// documented
#[deprecated]
pub(crate) unsafe extern "C" fn decl3();

#[unsafe(eii3)]
unsafe extern "C" fn impl3() {}

#[eii(eii_static)]
pub static DECL_STATIC: u64 = 5;

#[eii(eii_static_nodefault)]
static S2: u8;

#[decl2]
fn impl2(x: u64) -> u64 { x + 1 }

#[eii1(default)]
fn impl1_default(x: u64) { let _ = x; }
