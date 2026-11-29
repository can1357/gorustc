use std::arch::asm;
static S: i32 = 0;
extern "C" fn callee() {}
fn f(mut a: u64, b: u64) -> u64 {
    let c: u64;
    unsafe {
        asm!(
            "mov {c}, {a}",
            "add {c}, {b}",
            a = inout(reg) a,
            b = in(reg) b,
            c = lateout(reg) c,
            options(nostack, pure, nomem),
        );
        asm!("mov eax, {}", const 5, out("eax") _);
        asm!("call {}", sym callee, clobber_abi("C"));
        asm!("lea {}, [rip + {}]", out(reg) _, sym S);
        asm!("{0:e}", in(reg) a, options(att_syntax));
        asm!("", in("rcx") a, options(preserves_flags, noreturn));
    }
    a + c
}
