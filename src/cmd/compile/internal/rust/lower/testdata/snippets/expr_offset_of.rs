use std::mem::offset_of;
struct S { a: u8, b: (u16, u32) }
fn f() -> usize {
    offset_of!(S, a) + offset_of!(S, b.1)
}
