// Probe: #[link] cfg evaluation and order (`--print native-static-libs`).
#![feature(link_cfg)]
#[link(name = "m", cfg(unix))] unsafe extern "C" { fn cos(x: f64) -> f64; }
#[link(name = "never_win", cfg(windows))] unsafe extern "C" {}
#[link(name = "dl", cfg(not(target_feature = "crt-static")))] unsafe extern "C" {}
#[link(name = "pthread", cfg(all(target_os = "linux", any(target_pointer_width = "64", windows))))] unsafe extern "C" {}
#[link(name = "never_rust")] unsafe extern "Rust" {}
#[link(name = "util", cfg(any()))] unsafe extern "C" {}
#[link(name = "rt", cfg(all()))] unsafe extern "C" {}
pub fn f(x: f64) -> f64 { unsafe { cos(x) } }
