// edition:2024
cfg_select! {
    windows => { pub fn os() -> &'static str { "windows" } }
    unix => { pub fn os() -> &'static str { "unix" } pub const U: u8 = 1; }
    _ => { pub fn os() -> &'static str { "other" } }
}

cfg_select! {
    target_os = "macos" => { pub struct A; }
    _ => { pub struct B; }
    unix => { pub struct C; }
}

pub fn g() -> u32 {
    let x = cfg_select! {
        windows => 1,
        all(unix, not(debug_assertions)) => { 2 }
        _ => 3 + 4,
    };
    cfg_select! {
        unix => { let y = x + 1; }
        _ => {}
    }
    x
}

pub fn h() -> i32 {
    cfg_select! { any(windows, target_pointer_width = "64") => { 64 } _ => { 32 } }
}
