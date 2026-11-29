use std::arch::{asm, global_asm, naked_asm};

static mut COUNTER: u64 = 0;
extern "C" fn callee() {}

pub unsafe fn basic(x: u64, p: *mut u64) -> u64 {
    let mut y: u64;
    let mut z: u64 = 3;
    let w: u64;
    asm!("nop");
    asm!("nop", options(nomem, nostack));
    asm!("mov {}, {}", out(reg) y, in(reg) x);
    asm!("mov {0}, {1}", out(reg) y, in(reg) x);
    asm!("add {0}, {0}", inout(reg) z);
    asm!("add {a}, {b}", a = inout(reg) z, b = in(reg) x);
    asm!("add {}, {}", inlateout(reg) z, in(reg) x);
    asm!("mov {}, {}", lateout(reg) y, in(reg) x);
    asm!("xchg {0}, {1}", inout(reg) x => y, inout(reg) z => _);
    asm!("xchg {0}, {1}", inlateout(reg) x => z, in(reg) 1u64);
    asm!("mov eax, {0:e}", in(reg) x, out("eax") _);
    asm!("mov {0:r}, {0:x}", inout(reg) z);
    asm!("cpuid", inout("eax") 0u32 => _, out("ebx") _, out("ecx") _, out("edx") _);
    asm!("mov {}, {}", out(reg) y, const 42);
    asm!("lea {}, [rip + {}]", out(reg) y, sym COUNTER);
    asm!("call {}", sym callee, clobber_abi("C"));
    asm!("call {}", sym self::callee, clobber_abi("C", "system"));
    asm!("nop", clobber_abi("C"), options(preserves_flags));
    asm!("mov {}, [{}]", out(reg) w, in(reg) p, options(readonly, pure, nostack));
    asm!("mov {}, 1", out(reg) y, options(pure, nomem));
    asm!("ud2", options(noreturn));
    asm!("mov %rax, {}", in(reg) x, options(att_syntax));
    asm!("{} {{ }} ", options(raw));
    asm!("", "nop", "{}", in(reg) x);
    asm!(
        "mov {tmp}, {x}",
        "shl {tmp}, 1",
        "shl {x}, 2",
        "add {x}, {tmp}",
        x = inout(reg) z,
        tmp = out(reg) _,
    );
    asm!("nop\n\tnop\n  nop {}", in(reg) x);
    asm!(r"mov {0}, {1}", out(reg) y, in(reg) x);
    asm!(r#"/* "quoted" */ nop {}"#, in(reg) x);
    asm!("jmp {}", label { COUNTER += 1; });
    asm!("test {0}, {0}", "jz {1}", in(reg) x, label { return 0; }, options(nostack));
    asm!(concat!("mov {}", ", {}"), out(reg) y, in(reg) x);
    asm!("push {}", in(reg) x, options(may_unwind));
    asm!("nop", in("rdi") x, in("rsi") z);
    asm!("mov {}, {x}", out(reg) y, x = in(reg) x, in("r8") z);
    asm!("mov {x:e}, {y}", x = in(reg) x, y = in(reg_abcd) z);
    asm!("movq {}, {}", out(xmm_reg) _, in(reg) x);
    asm!("nop {}", in(reg) &mut y as *mut u64);
    asm!("nop {}", in(reg) if x > 1 { x } else { z });
    asm!("nop {}", const 1 + 2 * 3);
    asm!("nop {}", #[cfg(any())] in(reg) x, #[cfg(all())] in(reg) z);
    asm!("nop", #[cfg(any())] "nop {}", options(nomem));
    y + w
}

global_asm!("nop");
global_asm!(".globl foo", "foo:", "ret");
global_asm!("mov eax, {}", const 5);
global_asm!("call {}", sym callee);
global_asm!("movl %eax, %ebx", options(att_syntax));
global_asm!("{} raw", options(raw, att_syntax));
global_asm!(r#"
    .pushsection .text
    nop
    .popsection
"#);

#[unsafe(naked)]
pub extern "C" fn naked() -> u64 {
    naked_asm!("mov rax, {}", "ret", const 7)
}

#[unsafe(naked)]
pub extern "C" fn naked2() {
    naked_asm!("call {f}", "ret", f = sym callee, options(att_syntax))
}
