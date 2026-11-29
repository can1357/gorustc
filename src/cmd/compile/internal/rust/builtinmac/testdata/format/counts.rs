pub fn counts(a: f64, w: usize, p: usize) {
    let _ = format_args!("{0:1$}", a, w);
    let _ = format_args!("{:1$}", a, w);
    let _ = format_args!("{0:.1$}", a, p);
    let _ = format_args!("{:.*}", p, a);
    let _ = format_args!("{:.*} {}", p, a, a);
    let _ = format_args!("{} {:.*}", a, p, a);
    let _ = format_args!("{:.*} {:.*}", 1, a, 2, a);
    let _ = format_args!("{1:.*}", p, a);
    let _ = format_args!("{:>1$.2$}", a, w, p);
    let _ = format_args!("{:w$.p$}", a, w = w, p = p);
    let _ = format_args!("{:w$}", a, w = 5);
    let _ = format_args!("{x:w$.*}", 3, x = a, w = w);
    let _ = format_args!("{2:1$.*}", 2, w, a);
    let _ = format_args!("{:0w$}", a, w = w);
    let _ = format_args!("{:+.3e}", a);
    let _ = format_args!("{:#?} {:5?}", a, a);
}
