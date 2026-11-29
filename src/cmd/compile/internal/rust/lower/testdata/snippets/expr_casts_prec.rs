fn f(x: u8, y: i32) -> bool {
    let a = (x as i32) < y;
    let b = (x as u32) << 2;
    let c = x as i32 as i64;
    let d = -(x as i32);
    let e = (y + 1) as u8;
    let g = &x as *const u8;
    a && b > 0 && c > 0 && d < 0 && e > 0 && !g.is_null()
}
