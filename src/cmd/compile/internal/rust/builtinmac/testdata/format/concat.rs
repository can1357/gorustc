pub fn concat_fmt(a: i32, b: i32) {
    let _ = format_args!(concat!("a", "{}"), a);
    let _ = format_args!(concat!("{} ", "{}", "!"), a, b);
    let _ = format_args!(concat!("x=", 1, " {0} {0}"), a);
    let _ = format_args!(concat!("{{", "}}"));
}
