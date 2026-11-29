fn f() {
    let args = format_args!("{}", 1);
    let _ = std::fmt::format(format_args!("x{}y", 2));
}
