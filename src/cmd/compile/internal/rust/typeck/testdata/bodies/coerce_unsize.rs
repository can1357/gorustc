// Unsizing coercions: arrays to slices and sized types to trait objects,
// through `&`, `&mut`, `*const` and a user smart pointer implementing
// CoerceUnsized.
pub trait Shape {
    fn area(&self) -> u32;
}
pub struct Sq(pub u32);
impl Shape for Sq {
    fn area(&self) -> u32 {
        self.0
    }
}

pub struct MyPtr<T: ?Sized> {
    pub p: *const T,
}
impl<T: ?Sized + Unsize<U>, U: ?Sized> CoerceUnsized<MyPtr<U>> for MyPtr<T> {}

pub fn len_of(s: &[u8]) -> usize {
    0
}

pub fn array_to_slice() -> usize {
    let a = [1u8, 2, 3];
    len_of(&a)
}

pub fn array_to_slice_mut(a: &mut [i32; 4]) -> &mut [i32] {
    a
}

pub fn array_to_slice_ptr(a: *const [u16; 2]) -> *const [u16] {
    a
}

pub fn to_dyn(s: &Sq) -> u32 {
    let d: &dyn Shape = s;
    d.area()
}

pub fn to_dyn_let_annot() -> u32 {
    let s = Sq(3);
    let d: &dyn Shape = &s;
    d.area()
}

pub fn custom_ptr(p: MyPtr<Sq>) -> MyPtr<dyn Shape> {
    p
}

pub fn custom_ptr_slice(p: MyPtr<[u8; 8]>) -> MyPtr<[u8]> {
    p
}
