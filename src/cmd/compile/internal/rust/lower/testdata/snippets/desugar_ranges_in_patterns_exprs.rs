fn f(x: u8) -> bool {
    let r = 1..=x;
    r.contains(&3) && (0..x).len() > 0 && matches!(x, 1..=3 | 7..)
}
