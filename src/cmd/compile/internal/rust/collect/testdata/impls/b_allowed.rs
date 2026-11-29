// Incoherent impl whose every item has #[rustc_allow_incoherent_impl]: accepted.
#![feature(rustc_attrs)]
#![crate_type = "lib"]
extern crate a;
impl a::S {
    #[rustc_allow_incoherent_impl]
    pub fn remote() -> u32 { a::S::local() + 1 }
}
