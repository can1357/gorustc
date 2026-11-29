// Probe: #![no_builtins] marks every function (LLVM "no-builtins").
#![no_builtins]
#[unsafe(no_mangle)]
pub fn nob_fn() -> u32 { 1 }
