// Defining crate of a type that accepts incoherent inherent impls.
#![feature(rustc_attrs)]
#![crate_type = "lib"]
#[rustc_has_incoherent_inherent_impls]
pub struct S;
impl S {
    pub fn local() -> u32 { 1 }
}
