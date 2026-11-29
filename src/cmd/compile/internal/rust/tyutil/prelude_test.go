package tyutil

// preludeSrc models the parts of core/alloc/std the tests rely on, with the
// shapes that matter for the queries under test (fields, Drop impls,
// lang items, insignificant destructors).
const preludeSrc = `
#![feature(min_specialization)]
#[lang = "pointee_sized"] trait PointeeSized {}
#[lang = "meta_sized"] trait MetaSized: PointeeSized {}
#[lang = "sized"] trait Sized: MetaSized {}
#[lang = "clone"] trait Clone: Sized {
    #[lang = "clone_fn"] fn clone(&self) -> Self;
    #[lang = "clone_from_fn"] fn clone_from(&mut self, source: &Self) {}
}
#[lang = "copy"] trait Copy: Clone {}
impl Clone for u8 { fn clone(&self) -> Self { loop {} } }
impl Copy for u8 {}
impl Clone for u16 { fn clone(&self) -> Self { loop {} } }
impl Copy for u16 {}
impl Clone for u32 { fn clone(&self) -> Self { loop {} } }
impl Copy for u32 {}
impl Clone for u64 { fn clone(&self) -> Self { loop {} } }
impl Copy for u64 {}
impl Clone for u128 { fn clone(&self) -> Self { loop {} } }
impl Copy for u128 {}
impl Clone for usize { fn clone(&self) -> Self { loop {} } }
impl Copy for usize {}
impl Clone for i8 { fn clone(&self) -> Self { loop {} } }
impl Copy for i8 {}
impl Clone for i16 { fn clone(&self) -> Self { loop {} } }
impl Copy for i16 {}
impl Clone for i32 { fn clone(&self) -> Self { loop {} } }
impl Copy for i32 {}
impl Clone for i64 { fn clone(&self) -> Self { loop {} } }
impl Copy for i64 {}
impl Clone for i128 { fn clone(&self) -> Self { loop {} } }
impl Copy for i128 {}
impl Clone for isize { fn clone(&self) -> Self { loop {} } }
impl Copy for isize {}
impl Clone for bool { fn clone(&self) -> Self { loop {} } }
impl Copy for bool {}
impl Clone for char { fn clone(&self) -> Self { loop {} } }
impl Copy for char {}
impl Clone for f32 { fn clone(&self) -> Self { loop {} } }
impl Copy for f32 {}
impl Clone for f64 { fn clone(&self) -> Self { loop {} } }
impl Copy for f64 {}
impl<T: ?Sized> Clone for &T { fn clone(&self) -> Self { loop {} } }
impl<T: ?Sized> Copy for &T {}
impl<T: ?Sized> Clone for *const T { fn clone(&self) -> Self { loop {} } }
impl<T: ?Sized> Copy for *const T {}
impl<T: ?Sized> Clone for *mut T { fn clone(&self) -> Self { loop {} } }
impl<T: ?Sized> Copy for *mut T {}
#[lang = "drop"] trait Drop { fn drop(&mut self); }
unsafe auto trait Send {}
#[lang = "unsize"] trait Unsize<T: ?Sized> {}
#[lang = "dispatch_from_dyn"] trait DispatchFromDyn<T> {}
#[lang = "structural_peq"] trait StructuralPartialEq {}
#[lang = "fn_once"] #[rustc_paren_sugar] trait FnOnce<Args> {
    type Output;
    fn call_once(self, args: Args) -> Self::Output;
}
#[lang = "fn_mut"] #[rustc_paren_sugar] trait FnMut<Args>: FnOnce<Args> {
    fn call_mut(&mut self, args: Args) -> Self::Output;
}
#[lang = "fn"] #[rustc_paren_sugar] trait Fn<Args>: FnMut<Args> {
    fn call(&self, args: Args) -> Self::Output;
}
#[lang = "fn_ptr_trait"] trait FnPtr: Copy + Clone {
    #[lang = "fn_ptr_as_ptr"] fn addr(self) -> *const ();
}
#[lang = "discriminant_kind"] trait DiscriminantKind { type Discriminant; }
#[lang = "drop_glue"] fn drop_glue<T: ?Sized>(p: *mut T) {}

struct Global;
#[rustc_insignificant_dtor] #[lang = "owned_box"] struct Box<T: ?Sized, A = Global>(*const T, A);
impl<T: ?Sized, A> Drop for Box<T, A> { fn drop(&mut self) {} }
#[lang = "manually_drop"] struct ManuallyDrop<T: ?Sized> { value: T }
#[lang = "phantom_data"] struct PhantomData<T: ?Sized>;
#[lang = "unsafe_cell"] struct UnsafeCell<T: ?Sized> { value: T }
struct Cell<T: ?Sized> { value: UnsafeCell<T> }
union MaybeUninit<T> { uninit: (), value: ManuallyDrop<T> }
#[rustc_insignificant_dtor]
struct Vec<T> { ptr: *const T, cap: usize, len: usize }
impl<T> Drop for Vec<T> { fn drop(&mut self) {} }
struct String { vec: Vec<u8> }
impl Clone for String { fn clone(&self) -> Self { loop {} } }
#[derive(Clone, Copy)]
enum Option<T> { None, Some(T) }
#[derive(Clone, Copy)]
enum Result<T, E> { Ok(T), Err(E) }
#[rustc_insignificant_dtor] struct Rc<T: ?Sized> { ptr: *const T }
impl<T: ?Sized> Drop for Rc<T> { fn drop(&mut self) {} }
#[rustc_insignificant_dtor] struct Arc<T: ?Sized> { ptr: *const T }
impl<T: ?Sized> Drop for Arc<T> { fn drop(&mut self) {} }
#[lang = "pin"] struct Pin<Ptr> { pointer: Ptr }
impl<'a, T: ?Sized + Unsize<U>, U: ?Sized> DispatchFromDyn<&'a U> for &'a T {}
impl<'a, T: ?Sized + Unsize<U>, U: ?Sized> DispatchFromDyn<&'a mut U> for &'a mut T {}
impl<T: ?Sized + Unsize<U>, U: ?Sized> DispatchFromDyn<*const U> for *const T {}
impl<T: ?Sized + Unsize<U>, U: ?Sized> DispatchFromDyn<Box<U, Global>> for Box<T, Global> {}
impl<T: ?Sized + Unsize<U>, U: ?Sized> DispatchFromDyn<Rc<U>> for Rc<T> {}
impl<T: ?Sized + Unsize<U>, U: ?Sized> DispatchFromDyn<Arc<U>> for Arc<T> {}
impl<Ptr: DispatchFromDyn<U>, U> DispatchFromDyn<Pin<U>> for Pin<Ptr> {}
#[lang = "dyn_metadata"] struct DynMetadata<Dyn: ?Sized> { vtable_ptr: *const (), phantom: PhantomData<Dyn> }

#[lang = "async_drop"] trait AsyncDrop { async fn drop(self: Pin<&mut Self>); }
#[lang = "future_trait"] trait Future {
    type Output;
    #[lang = "poll"] fn poll(self: Pin<&mut Self>) -> u8;
}
#[lang = "iterator"] trait Iterator {
    type Item;
    #[lang = "next"] fn next(&mut self) -> Option<Self::Item>;
    fn count(self) -> usize where Self: Sized { 0 }
}
#[lang = "coroutine"] trait Coroutine<R> {
    type Yield;
    #[lang = "coroutine_resume"] fn resume(self: Pin<&mut Self>, arg: R) -> u8;
}
`
