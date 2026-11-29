// Slice and array patterns: fixed arrays, `..` in the middle, rest
// bindings `rest @ ..` on arrays (array-typed rest) and slices, slice
// patterns through references, and array type inference from an
// irrefutable pattern.
pub fn array_exact(a: [u32; 3]) -> u32 {
    let [x, y, z] = a;
    x + y + z
}

pub fn array_ends(a: &[u8; 5]) -> u8 {
    let [first, .., last] = a;
    *first + *last
}

pub fn array_rest(a: [u16; 4]) -> u16 {
    let [head, rest @ ..] = a;
    head + rest[0]
}

pub fn array_rest_middle(a: &mut [u16; 4]) {
    let [_, mid @ .., _] = a;
    mid[1] = 3;
}

pub fn slice_match(s: &[i32]) -> i32 {
    match s {
        [] => 0,
        [x] => *x,
        [x, y] => *x + *y,
        [x, rest @ ..] => *x + rest[0],
    }
}

pub fn slice_tail(s: &[u8]) -> usize {
    if let [.., a, b] = s {
        (*a as usize) + (*b as usize)
    } else {
        0
    }
}

pub fn infer_array() -> u32 {
    let [a, b] = [1, 2];
    a + b
}
