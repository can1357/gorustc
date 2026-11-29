#![feature(derive_const, const_trait_impl, const_clone, const_default, const_cmp)]

#[derive_const(Clone, PartialEq, Eq, PartialOrd, Ord, Default)]
struct Plain(u8, u16);

#[derive_const(Clone, PartialEq, Default)]
struct Generic<T, U: Copy>
where
    T: Copy,
{
    a: Option<T>,
    b: Vec<U>,
}

#[derive_const(PartialEq, Eq)]
enum E<T> {
    A(T),
    B,
}

#[derive(Clone)]
#[derive_const(PartialEq)]
#[repr(packed)]
struct Packed<T: Copy>(T);

fn body() {
    #[derive_const(Clone, Default)]
    struct Local<T>(T);
}
