use std::arch::asm;
fn f() -> i32 {
    unsafe {
        asm!("jmp {}", label { return 1; });
    }
    0
}
