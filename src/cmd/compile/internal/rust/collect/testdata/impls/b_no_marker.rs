// Primitive impl outside a rustc_coherence_is_core crate needs the attribute
// on every item.
#![feature(rustc_attrs)]
#![crate_type = "lib"]
impl u8 {
    #[rustc_allow_incoherent_impl]
    pub fn ok() {}
}
