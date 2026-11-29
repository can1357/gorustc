//@ edition: 2021
// Match ergonomics on edition 2021: `mut` resets the default binding mode,
// explicit `ref` under an inherited reference, and `&`/`&mut` patterns
// matching under a default `ref` binding mode (they reset it and eat the
// underlying reference).
pub fn mut_resets(o: &Option<u32>) -> u32 {
    match o {
        Some(mut x) => {
            x += 1;
            x
        }
        None => 0,
    }
}

pub fn ref_under_inherited(o: &Option<u32>) -> u32 {
    match o {
        Some(ref x) => *x,
        None => 0,
    }
}

pub fn and_under_inherited(o: &Option<&u32>) -> u32 {
    match o {
        Some(&x) => x,
        None => 0,
    }
}

pub fn and_mut_under_inherited(o: &mut Option<&mut u32>) -> u32 {
    match o {
        Some(&mut x) => x,
        None => 0,
    }
}

pub fn tuple_mut_reset(t: &(u32, u32)) -> u32 {
    let (mut a, b) = t;
    a += *b;
    a
}
