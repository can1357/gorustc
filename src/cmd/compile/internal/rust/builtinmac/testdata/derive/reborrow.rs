#![feature(reborrow)]
use std::marker::{CoerceShared, Reborrow};

#[derive(Reborrow)]
struct Unit;

#[derive(Reborrow)]
struct Mut<'a, T>(&'a mut T);

#[derive(Reborrow, CoerceShared)]
#[coerce_shared(Ref<'a, T>)]
struct MutRef<'a, T: ?Sized> {
    r: &'a mut T,
}

struct Ref<'a, T: ?Sized>(&'a T);

#[derive(Reborrow, CoerceShared)]
#[coerce_shared(Shared<'a, 'b, U, N>)]
struct Two<'a, 'b, U: Clone, const N: usize = 2>
where
    U: Default,
{
    a: &'a mut U,
    b: &'b mut [U; N],
}

struct Shared<'a, 'b, U, const N: usize>(&'a U, &'b [U; N]);

#[derive(Reborrow, CoerceShared)]
#[coerce_shared(Clash<'a, 'a_>)]
struct Clash<'a, 'a_> {
    a: &'a mut u8,
    b: &'a_ mut u8,
}

#[derive(CoerceShared)]
#[coerce_shared(NoLifetimes<T>)]
struct NoLifetimes<T = u8>(T);

#[derive(Reborrow)]
struct Defaults<'a, T = u32, const N: usize = 1>(&'a mut [T; N]);

#[derive(Reborrow)]
struct r#Raw<'r#a>(&'r#a mut ());

#[derive(CoerceShared)]
#[coerce_shared(crate::Ref<'a, str>)]
struct Path<'a>(&'a mut str);

#[derive(Reborrow)]
#[allow(dead_code)]
struct Attrs<'a, #[allow(unused)] T>(&'a mut T);

#[derive(Reborrow, CoerceShared)]
#[coerce_shared(Ref<'x, X>)]
struct Rename<'x, X>(&'x mut X);

fn body() {
    #[derive(Reborrow)]
    struct Local<'a>(&'a mut u8);
}
