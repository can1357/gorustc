// edition:2021
#![feature(concat_bytes)]
pub fn strings() {
    let _a = concat!("a", 1, -2, 2.5, -0.5e3, true, false, 'c', '\n', "x\"y", r"raw\n");
    let _b = concat!();
    let _c = concat!(stringify!(a + b), concat!("nested", 9));
    let _d = stringify!(x + y * (z - 1) [a, b] { c; } #[attr] fn f<'a>(x: &'a u8) -> ! {});
    let _e = stringify!(a::b::<c> ! $ # == != <= .. ..= ... ::);
    let _f = concat_bytes!(b"ab", b'c', [1, 2, 255], [7u8; 3], b"\x00\xff");
    let _g = stringify!();
    let _h = concat!("é", 'ü', "\u{1F600}");
}

pub fn locations() -> u32 {
    let _f = file!();
    let _m = module_path!();
    line!() + column!()
        + line!()
}

pub mod inner {
    pub fn f() -> &'static str { module_path!() }
    pub mod deeper { pub fn g() -> &'static str { module_path!() } }
}

pub fn env() {
    let _a = env!("TEST_VAR");
    let _b = env!("TEST_VAR", "custom message");
    let _c = option_env!("TEST_VAR");
    let _d = option_env!("SURELY_NOT_SET_VARIABLE");
    let _e = env!(concat!("TEST", "_VAR"));
}

pub fn includes() {
    let _s = include_str!("data.txt");
    let _b = include_bytes!("data.txt");
}

pub fn cfgs() -> bool {
    cfg!(unix) && !cfg!(windows) && cfg!(all(unix, target_os = "linux", not(target_os = "macos")))
        && cfg!(any(windows, debug_assertions,)) && cfg!(true) && !cfg!(false)
        && cfg!(target_pointer_width = "64")
}
