#![feature(derive_coerce_pointee)]
use std::marker::CoercePointee;

#[derive(CoercePointee)]
#[repr(transparent)]
struct MyBox<T: ?Sized>(Box<T>);

#[derive(CoercePointee)]
#[repr(transparent)]
pub struct Named<'a, T: ?Sized> {
    ptr: &'a T,
}

#[derive(CoercePointee)]
#[repr(transparent)]
struct Multi<'a, U: Clone, #[pointee] T: ?Sized + 'a, V = u8> {
    ptr: &'a T,
    _u: std::marker::PhantomData<(U, V)>,
}

#[derive(CoercePointee)]
#[repr(transparent)]
struct WhereSized<T>
where
    T: ?Sized,
{
    ptr: *const T,
}

#[derive(CoercePointee)]
#[repr(transparent)]
struct BoundsMention<'a, U: AsRef<T>, #[pointee] T: ?Sized + PartialEq<T>>
where
    U: Clone,
    Vec<T>: Send,
    T: Sync,
{
    ptr: &'a T,
    u: std::marker::PhantomData<U>,
}

#[derive(CoercePointee)]
#[repr(transparent)]
struct ConstParam<T: ?Sized, const N: usize = 4> {
    ptr: Box<T>,
}

#[derive(CoercePointee)]
#[repr(transparent)]
struct HigherRanked<T: ?Sized>
where
    for<'x> &'x T: Copy,
{
    ptr: Box<T>,
}

#[derive(CoercePointee)]
#[repr(transparent)]
struct Qualified<T: ?Sized + core::marker::Sized>(::std::rc::Rc<T>);

#[derive(CoercePointee)]
#[repr(transparent)]
struct GlobalSized<T: ?::core::marker::Sized>(std::sync::Arc<T>);

#[derive(CoercePointee)]
#[repr(transparent)]
struct r#Raw<r#T: ?Sized>(Box<r#T>);

#[derive(CoercePointee)]
#[repr(transparent)]
#[allow(dead_code)]
struct Attr<T: ?Sized + std::fmt::Debug>(Box<T>);

#[derive(CoercePointee)]
#[repr(transparent)]
struct Default2<'a, T: ?Sized + 'a = dyn Send>(&'a T);

fn body() {
    #[derive(CoercePointee)]
    #[repr(transparent)]
    struct Local<T: ?Sized>(Box<T>);
}
