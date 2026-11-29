unsafe fn danger(p: *const i32) -> i32 { unsafe { *p } }
fn f(x: i32) -> i32 {
    let p = &x as *const i32;
    let a = unsafe { danger(p) };
    unsafe {
        let b = *p;
        a + b
    }
}
