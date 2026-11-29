// Probe: symbol names, binding and sections of codegen attributes
// (`nm`/`objdump -t` of the object file). Names match codegenCases in
// codegen_attrs_test.go.
#![feature(linkage, rustc_attrs)]
#![allow(internal_features, dead_code)]

#[unsafe(no_mangle)] pub extern "C" fn nm_fn() {}
#[unsafe(export_name = "exported_sym")] pub extern "C" fn en_fn() {}
#[unsafe(no_mangle)] #[unsafe(export_name = "both_export")] pub extern "C" fn both_fn() {}
#[unsafe(export_name = "both_export2")] #[unsafe(no_mangle)] pub extern "C" fn both_fn2() {}
#[unsafe(no_mangle)] #[unsafe(link_section = ".text.custom")] pub extern "C" fn sect_fn() {}
#[unsafe(no_mangle)] #[linkage = "weak"] pub extern "C" fn weak_fn() {}
#[unsafe(no_mangle)] #[used] static USED_STATIC: u32 = 1;
#[unsafe(no_mangle)] #[unsafe(link_section = ".data.custom")] static SECT_STATIC: u32 = 2;
#[rustc_std_internal_symbol] pub fn internal_fn() {}

unsafe extern "C" {
    #[link_name = "real_c_name"] fn renamed_c();
    fn plain_c();
    #[linkage = "extern_weak"] static weak_static: Option<extern "C" fn()>;
    #[rustc_std_internal_symbol] fn internal_decl();
}

#[unsafe(no_mangle)]
pub extern "C" fn caller() -> bool {
    unsafe {
        renamed_c();
        plain_c();
        internal_decl();
        weak_static.is_some()
    }
}
