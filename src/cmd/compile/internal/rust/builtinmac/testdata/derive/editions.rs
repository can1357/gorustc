// edition:2015
#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord, Hash, Default)]
struct S {
    async: u8,
    dyn: u16,
    try: u32,
}

#[derive(Debug, Clone)]
enum E {
    async,
    await(u8),
}
