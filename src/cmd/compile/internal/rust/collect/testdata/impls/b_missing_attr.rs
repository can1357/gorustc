// Incoherent impl with an item lacking #[rustc_allow_incoherent_impl]: rejected.
#![feature(rustc_attrs)]
#![crate_type = "lib"]
extern crate a;
impl a::S {
    pub fn remote() {}
}
