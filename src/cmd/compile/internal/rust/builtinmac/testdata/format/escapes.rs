pub fn escapes(a: i32) {
    let _ = format_args!("{{}}");
    let _ = format_args!("{{{}}}", a);
    let _ = format_args!("{{a}} {a}");
    let _ = format_args!("a\nb {} c\td", a);
    let _ = format_args!("\u{1F600} {}", a);
    let _ = format_args!("\x41\x42 {a}");
    let _ = format_args!("\"quoted\" \\ {}", a);
    let _ = format_args!("é ü 日本 {a} ß");
    let _ = format_args!(r"raw {a} \n");
    let _ = format_args!(r#"raw "hash" {} {{}}"#, a);
    let _ = format_args!(r##"raw ## "#" {a}"##);
    let _ = format_args!("line one
line two {a}
    indented {}", 1);
    let _ = format_args!("cont \
        {a} after");
    let _ = format_args!("\0 nul {a}");
    let _ = format_args!("\u{e9}{a}\u{301}");
    let _ = format_args!("tab\t{a:>4}\r\n");
    let _ = format_args!("{a}'{a}'");
}
