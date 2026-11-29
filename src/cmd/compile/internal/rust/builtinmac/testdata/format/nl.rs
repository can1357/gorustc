#![feature(format_args_nl, const_format_args)]
pub fn nl(a: i32, s: &str) {
    let _ = std::format_args_nl!("");
    let _ = std::format_args_nl!("hello");
    let _ = std::format_args_nl!("{} {a}", s);
    let _ = std::format_args_nl!("{a:>5}\n");
    let _ = std::format_args_nl!(r"raw {a}");
    let _ = core::format_args_nl!("x\ty {}", 1,);
    let _ = core::const_format_args!("const {}", 1);
    let _ = core::const_format_args!("const");
}
