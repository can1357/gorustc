use std::arch::{global_asm, naked_asm};
global_asm!(".globl foo", "foo: ret");
#[unsafe(naked)]
extern "C" fn naked() -> i32 {
    naked_asm!("mov eax, 42", "ret")
}
