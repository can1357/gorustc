// In a #![rustc_coherence_is_core] crate primitive impls need no attribute.
#![feature(no_core, rustc_attrs, lang_items)]
#![no_core]
#![rustc_coherence_is_core]
#![crate_type = "lib"]
#[lang = "pointee_sized"]
pub trait PointeeSized {}
#[lang = "meta_sized"]
pub trait MetaSized: PointeeSized {}
#[lang = "sized"]
pub trait Sized: MetaSized {}
impl u8 {
    pub fn f() {}
}
impl bool {}
