// CoerceMany: LUBs of if/match/break-with-value arms, never-typed arms,
// fn items and closures meeting at fn pointers, `&mut`/`&` arms.
pub fn f1(x: i32) -> i32 {
    x
}
pub fn f2(x: i32) -> i32 {
    x
}

pub fn if_never(b: bool) -> i32 {
    if b { 1 } else { return 2 }
}

pub fn match_never(o: Option<u8>) -> u8 {
    match o {
        Some(v) => v,
        None => loop {},
    }
}

pub fn fn_item_lub(b: bool) -> i32 {
    let f = if b { f1 } else { f2 };
    f(1)
}

pub fn fn_item_match_lub(n: u8) -> i32 {
    let f = match n {
        0 => f1,
        1 => f2,
        _ => f1,
    };
    f(2)
}

pub fn closure_fn_lub(b: bool) -> i32 {
    let f = if b { f1 } else { |x: i32| x - 1 };
    f(3)
}

pub fn mut_shared_lub<'a>(b: bool, x: &'a mut i32, y: &'a i32) -> &'a i32 {
    if b { x } else { y }
}

pub fn break_value(n: i32) -> i32 {
    let r = loop {
        if n > 3 {
            break n;
        }
        break 0;
    };
    r
}

pub fn break_never(n: i32) -> u8 {
    loop {
        if n > 0 {
            break 1;
        }
        return 2;
    }
}

pub fn expected_slice_lub<'a>(b: bool, x: &'a [u8; 2], y: &'a [u8; 3]) -> &'a [u8] {
    if b { x } else { y }
}
