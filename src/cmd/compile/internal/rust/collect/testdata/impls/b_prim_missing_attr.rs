// Primitive impl outside a rustc_coherence_is_core crate with an item lacking
// the attribute: rejected.
#![feature(rustc_attrs)]
#![crate_type = "lib"]
impl u8 {
    pub fn bad() {}
}
