fn f() {
    let a = "hello";
    let b = "esc \n \t \\ \" \' \0 \x7f \u{1F600}";
    let c = r"raw \n";
    let d = r#"raw "quoted""#;
    let e = b"bytes\x00\xff";
    let g = br"raw bytes";
    let h = 'c';
    let i = '\n';
    let j = '\u{41}';
    let k = b'x';
    let l = b'\xff';
    let m = c"cstr";
    let n = true;
    let o = false;
    let p = "multi
line";
}
