fn f(x: i32, p: &u8) {
    let a = x as u8;
    let b = x as f64;
    let c = 3.7f64 as i32;
    let d = p as *const u8 as usize;
    let e = 'a' as u32;
    let g = true as i32;
    let h = f as fn(i32, &u8);
    let i = &[1, 2][..] as &[i32];
}
