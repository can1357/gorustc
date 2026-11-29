use std::arch::asm;
fn f(x: u64) -> u64 {
    let y: u64;
    unsafe {
        asm!("nop");
        asm!("mov {0}, {1}", out(reg) y, in(reg) x);
        asm!("add {0}, 1", inout(reg) x => _);
    }
    y
}
