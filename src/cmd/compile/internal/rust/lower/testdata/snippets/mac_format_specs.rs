fn f(x: i32, y: f64, s: &str) -> String {
    let a = format!("{:?}", x);
    let b = format!("{:#x} {:08b} {:>8.3}", x, x, y);
    let c = format!("{0} {0} {1}", x, s);
    let d = format!("{name}", name = s);
    let e = format!("{x} {y:.2} {s:?}");
    let g = format!("{{literal}} {}", x);
    let h = format!("{:width$}", x, width = 10);
    let i = format!("{:.*}", 2, y);
    let j = format!("{:+} {:<5} {:^5} {:e}", x, s, s, y);
    a
}
