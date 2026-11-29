#![feature(reborrow)]
use std::marker::{CoerceShared, Reborrow};

struct R<'a, T: ?Sized>(&'a T);
struct R2<'a, 'b, T, const N: usize>(&'a T, &'b [u8; N]);

#[derive(Reborrow)]
pub struct Named<'a> {
    pub a: &'a mut u8,
    b: &'a mut u16,
}

#[derive(Reborrow)]
struct Where<'a, T>
where
    T: Clone + 'a,
{
    t: &'a mut T,
}

#[derive(Reborrow)]
struct ConstOnly<const N: usize>([u8; N]);

#[derive(Reborrow)]
struct Bounds<'a, 'b: 'a, T: Iterator<Item = u8> + ?Sized>(&'a mut T, &'b mut ());

#[derive(CoerceShared)]
#[coerce_shared(R<'a, u8>)]
struct Fields<'a> {
    a: &'a mut u8,
    b: &'a mut u8,
    c: (),
}

#[derive(CoerceShared)]
#[coerce_shared(R<'a, T>)]
struct WhereShared<'a, T>(&'a mut T)
where
    T: Default;

#[derive(CoerceShared)]
#[coerce_shared(R2<'a, 'b, T, N>)]
struct ConstShared<'a, 'b, T, const N: usize = 4>(&'a mut T, &'b mut [u8; N]);

#[derive(CoerceShared)]
#[coerce_shared(R<'r#a, r#T>)]
struct r#RawShared<'r#a, r#T>(&'r#a mut r#T);

#[derive(Reborrow, CoerceShared)]
#[coerce_shared(R<'b, [T]>)]
struct Unused<'a, 'b, T>(&'a mut (), &'b mut [T]);

#[derive(CoerceShared)]
#[coerce_shared(R<'static, u8>)]
struct Static<'a>(&'a mut u8);

fn body() {
    #[derive(CoerceShared)]
    #[coerce_shared(R<'a, T>)]
    struct LocalShared<'a, T: Copy>(&'a mut T);
    #[derive(Reborrow, CoerceShared)]
    #[coerce_shared(R<'a, u8>)]
    struct LocalBoth<'a> {
        x: &'a mut u8,
    }
}
