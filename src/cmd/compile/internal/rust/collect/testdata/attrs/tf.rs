// Probe: closures inherit #[target_feature] (unless #[inline(always)]) and
// #[optimize]; LLVM IR function attributes.
#![feature(stmt_expr_attributes)]

#[target_feature(enable = "avx2")]
#[unsafe(no_mangle)]
pub unsafe fn tf_outer() -> u32 {
    let plain = || 1u32;
    let always = #[inline(always)] || 2u32;
    plain() + always()
}

#[optimize(size)]
#[unsafe(no_mangle)]
pub fn opt_outer() -> u32 {
    let c = || 3u32;
    c()
}
