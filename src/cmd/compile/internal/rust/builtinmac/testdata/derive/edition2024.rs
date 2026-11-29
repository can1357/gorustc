// edition:2024
#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord, Hash, Default)]
struct S {
    r#gen: u8,
    r#async: u16,
}

#[derive(Debug, Clone, Default)]
enum E {
    #[default]
    r#gen,
    r#try(u8),
}
