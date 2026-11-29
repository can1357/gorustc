// edition:2015
pub fn stmts(a: i32) {
    format_args!("{}", a);
    let _x = format_args!("{a} {a:?}");
    let _ = (format_args!("{}", 1), format_args!("{0}{0}", 2));
    let f = |v: i32| format_args!("{v}").to_string();
    match a { _ => format_args!("{:5}|", a) };
}
