// Straight-line async fns, locals live across one or several awaits,
// loops, borrows across awaits, early return and generics.
#![crate_type = "lib"]

pub async fn noop() {}

pub async fn val() -> u32 { 7 }

// One await.
pub async fn one(x: u32) -> u32 {
    noop().await;
    x
}

// A local live across both awaits.
pub async fn two(x: u32) -> u32 {
    let a = x + 1;
    noop().await;
    noop().await;
    a
}

// `a` lives across the first await only, `b` across the second only:
// they may overlap.
pub async fn overlap() -> u32 {
    let a = val().await;
    let a2 = a;
    noop().await;
    let b = a2 + 1;
    noop().await;
    b
}

// An await inside a loop.
pub async fn looped(n: u32) -> u32 {
    let mut i = 0;
    let mut s = 0;
    while i < n {
        s += val().await;
        i += 1;
    }
    s
}

pub fn use_ref(_: &u32) {}

// A borrowed local across an await.
pub async fn borrowed() {
    let x = 5u32;
    let r = &x;
    noop().await;
    use_ref(r);
}

// Early return.
pub async fn early(c: bool) -> u32 {
    if c {
        return 1;
    }
    let v = val().await;
    v + 2
}

// Nested calls: the awaited future of another async fn lives in the state.
pub async fn nested() -> u32 {
    let a = one(1).await;
    let b = two(a).await;
    b
}

// Generic async fn.
pub async fn generic<T>(t: T) -> T {
    noop().await;
    t
}

// An index local saved across an await.
pub async fn indexed(a: [u32; 4], i: usize) -> u32 {
    noop().await;
    a[i]
}

// No await at all, never returns.
pub async fn forever() -> u32 {
    loop {
        noop().await;
    }
}
