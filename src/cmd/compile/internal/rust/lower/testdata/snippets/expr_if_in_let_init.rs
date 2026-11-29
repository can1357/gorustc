fn f(x: i32) -> i32 {
    let y = if x > 0 { x } else { -x };
    let z = match y { 0 => 1, n => n };
    let w = loop { break 3; };
    y + z + w
}
