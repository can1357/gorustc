// Literal and range patterns: integers (incl. negative), char and integer
// inclusive/exclusive/half-open ranges, floats, bools, &str literals and
// byte-string literals against arrays and slices.
pub fn ints(x: i32) -> u8 {
    match x {
        -1 => 0,
        0 => 1,
        1..=9 => 2,
        10..20 => 3,
        20.. => 4,
        _ => 5,
    }
}

pub fn chars(c: char) -> u8 {
    match c {
        'a'..='z' => 0,
        'A'..'Z' => 1,
        '_' => 2,
        ..='9' => 3,
        _ => 4,
    }
}

pub fn through_ref(r: &u8) -> bool {
    match r {
        0 | 1 => true,
        2..=5 => true,
        _ => false,
    }
}

pub fn floats(f: f64) -> bool {
    match f {
        0.0 => true,
        1.5..=2.5 => true,
        _ => false,
    }
}

pub fn bools(b: (bool, bool)) -> u8 {
    match b {
        (true, false) => 1,
        (false, true) => 2,
        _ => 0,
    }
}

pub fn strs(s: &str) -> u8 {
    match s {
        "a" => 1,
        "bc" => 2,
        _ => 0,
    }
}

pub fn byte_array(b: &[u8; 2]) -> bool {
    match b {
        b"ok" => true,
        _ => false,
    }
}

pub fn byte_slice(b: &[u8]) -> u8 {
    match b {
        b"" => 0,
        b"xy" => 2,
        _ => 1,
    }
}

pub fn suffixed(x: u64) -> bool {
    match x {
        3u64 => true,
        _ => false,
    }
}
