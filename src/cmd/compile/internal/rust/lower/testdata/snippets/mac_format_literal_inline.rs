fn f() -> String {
    let a = format!("{} {} {}", 1, "two", 'c');
    let b = format!("{}", true);
    let c = format!("{} {}", 1.5, -3);
    let d = format!("{:?}", "dbg");
    a
}
