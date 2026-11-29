// Default binding modes (edition 2024): bindings through `&` and `&mut`
// scrutinees, nested references, explicit `ref`/`ref mut`/`mut` without an
// inherited reference, `&`/`&mut` patterns against real references, and
// binding modes in `let` and parameters.
pub struct Pair {
    pub a: u32,
    pub b: u64,
}

pub fn through_shared(o: &Option<u32>) -> u32 {
    match o {
        Some(x) => *x,
        None => 0,
    }
}

pub fn through_mut(o: &mut Option<u32>) {
    if let Some(x) = o {
        *x += 1;
    }
}

pub fn nested_refs(o: &&Option<&u32>) -> u32 {
    match o {
        Some(x) => **x,
        None => 0,
    }
}

pub fn mut_then_shared(p: &mut (u32, &Pair)) -> u64 {
    let (n, Pair { a, b }) = p;
    *n += *a;
    *b
}

pub fn explicit_ref(p: Pair) -> u64 {
    let Pair { ref a, ref b } = p;
    *b + (*a as u64)
}

pub fn explicit_ref_mut(mut p: Pair) -> u32 {
    let Pair { ref mut a, .. } = p;
    *a += 1;
    p.a
}

pub fn mut_by_value(t: (u32, u32)) -> u32 {
    let (mut x, y) = t;
    x += y;
    x
}

pub fn ref_pattern(r: &(u32, u32)) -> u32 {
    let &(x, y) = r;
    x + y
}

pub fn ref_mut_pattern(r: &mut (u32, u32)) -> u32 {
    let &mut (ref mut x, y) = r;
    *x += y;
    *x
}

pub fn param_patterns(&a: &u32, (b, c): (u32, &u32)) -> u32 {
    a + b + *c
}

pub fn ref_in_option(o: Option<&u32>) -> u32 {
    match o {
        Some(&n) => n,
        None => 0,
    }
}
