// Calls of generic functions with inferred and explicit arguments.
pub fn id<T>(x: T) -> T {
    x
}

pub fn pair<A, B>(a: A, b: B) -> (A, B) {
    (a, b)
}

pub fn first<T: Copy>(xs: &[T]) -> T {
    xs[0]
}

pub fn calls() {
    let a = id(5);
    let b = id::<u64>(5);
    let c: i8 = id(1);
    let p = pair(a, true);
    let arr = [1u32, 2, 3];
    let f = first(&arr);
}
