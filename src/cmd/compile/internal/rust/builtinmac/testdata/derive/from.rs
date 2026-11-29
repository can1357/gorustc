#![feature(derive_from)]
use std::from::From;

#[derive(From)]
struct Tuple(u32);

#[derive(From)]
pub struct Named {
    pub inner: String,
}

#[derive(From)]
struct Generic<T: Clone>(T);

#[derive(From)]
struct GenericNamed<'a, T: Copy + 'a, U>
where
    U: Default,
{
    x: &'a (T, U),
}

#[derive(From)]
struct Consts<T, const N: usize = 3>([T; N]);

#[derive(From)]
#[repr(packed)]
struct Packed(u64);

#[derive(From)]
struct Projection<T: Iterator>(<T as Iterator>::Item);

#[derive(From)]
struct VecOf<T>(Vec<T>);

#[derive(From)]
struct FnPtr<U>(for<'x> fn(&'x U) -> U);

#[derive(From)]
struct r#Raw {
    r#type: u8,
}

#[derive(From)]
#[allow(dead_code)]
struct Lifetime<'a>(&'a str);

#[derive(From)]
struct Unit2((), );

fn body() {
    #[derive(From)]
    struct Local<T>(T);
    #[derive(From)]
    struct LocalNamed {
        v: i8,
    }
}
