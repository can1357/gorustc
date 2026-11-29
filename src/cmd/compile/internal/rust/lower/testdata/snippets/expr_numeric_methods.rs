fn f() -> i32 {
    let a = 1i32.max(2);
    let b = 1.5f64.floor() as i32;
    let c = (-3i32).abs();
    let d = 2.0_f32.sqrt() as i32;
    a + b + c + d
}
