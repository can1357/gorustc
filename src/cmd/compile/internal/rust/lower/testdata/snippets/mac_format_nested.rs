fn f(x: i32) -> String {
    let inner = format!("{}", format!("{x}"));
    let s = String::from("a");
    format!("{s}{inner}{}", x + 1)
}
