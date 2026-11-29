#![crate_type = "lib"]

#[inline(never)]
pub fn opaque<T>(x: T) -> T { x }

#[inline(never)]
pub fn observe<T>(x: &T) { let _ = x; }

pub struct Pair { pub a: [u64; 4], pub b: [u64; 4] }

pub enum E { A([u64; 4]), B(u32) }

// Copy of an address-observed local into the return place.
pub fn tail_copy(x: [u64; 4]) -> [u64; 4] {
    let y = x;
    observe(&y);
    y
}

// Nested aggregate built from locals: unified into fields.
pub fn nested(a: [u64; 4], b: [u64; 4]) -> Pair {
    let x = opaque(a);
    let y = opaque(b);
    observe(&x);
    Pair { a: x, b: y }
}

// Enum aggregate.
pub fn enum_agg(a: [u64; 4]) -> E {
    let x = opaque(a);
    observe(&x);
    E::A(x)
}

// Tuple swapped through a temp: aliasing fixup.
pub fn swap_tuple(p: ([u64; 4], [u64; 4])) -> ([u64; 4], [u64; 4]) {
    let (a, b) = p;
    observe(&a);
    (b, a)
}

// Branches: storage reconstruction across blocks.
pub fn branches(c: bool, a: [u64; 4]) -> [u64; 4] {
    let r = if c {
        let t = opaque(a);
        observe(&t);
        t
    } else {
        let u = [7; 4];
        observe(&u);
        u
    };
    r
}

// Index locals are unprojectable.
pub fn index(v: [[u64; 4]; 3], i: usize) -> [u64; 4] {
    let j = opaque(i);
    let x = v[j];
    observe(&x);
    x
}
