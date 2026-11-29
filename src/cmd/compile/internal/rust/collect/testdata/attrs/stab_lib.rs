// Probe: stability inheritance in a staged_api crate.
#![feature(staged_api, rustc_attrs)]
#![allow(internal_features)]
#![stable(feature = "probe_root", since = "1.0.0")]

#[unstable(feature = "umod", issue = "none")]
pub mod umod {
    pub fn inner() {}
    pub struct InnerS { pub f: u32 }
}
#[stable(feature = "smod", since = "1.0.0")]
pub mod smod {
    #[stable(feature = "s_struct", since = "1.0.0")]
    pub struct St { #[stable(feature = "s_struct", since = "1.0.0")] pub field: u32 }
    #[stable(feature = "s_enum", since = "1.0.0")]
    pub enum En { #[stable(feature = "s_enum", since = "1.0.0")] V1, #[unstable(feature = "v2", issue = "none")] V2 }
    #[unstable(feature = "u_old", issue = "none")]
    pub fn old() {}
    #[unstable(feature = "u_implied", issue = "none", implied_by = "u_old")]
    pub fn implied() {}
    #[stable(feature = "s_cfn", since = "1.0.0")]
    #[rustc_const_unstable(feature = "cu1", issue = "none")]
    pub const fn cfn() -> u32 { 1 }
    #[unstable(feature = "u_ustruct", issue = "none")]
    pub struct UStruct { pub g: u32 }
}
