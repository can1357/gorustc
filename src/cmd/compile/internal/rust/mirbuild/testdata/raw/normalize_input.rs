// Input of TestNormalizeRustcBuiltRawDump: exercises every borrowck-only
// artifact NormalizeRustcBuilt removes (user type annotations, FakeRead,
// PlaceMention, fake borrows, falseEdge, falseUnwind).
pub enum Opt {
    None,
    Some(i32),
}

#[inline(never)]
pub fn normalize_input(o: Opt, n: i32) -> i32 {
    let mut s: i32 = 0;
    while s < n {
        s += 1;
    }
    let v = match o {
        Opt::Some(x) if x > s => x,
        Opt::Some(_) => 1,
        Opt::None => 0,
    };
    v ^ s
}
