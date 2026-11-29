fn f() -> (char, u8, &'static [u8]) {
    ('\'', b'\'', b"\"\\")
}
fn g() -> &'static str { "\u{0}\u{7f}\u{ff}\u{10ffff}" }
