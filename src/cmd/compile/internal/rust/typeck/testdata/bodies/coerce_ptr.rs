// Reference and raw-pointer coercions: reborrows, deref coercion through a
// user Deref impl, mutability weakening, ref-to-raw and `!` to any type.
pub struct Wrap<T> {
    pub inner: T,
}
impl<T> Deref for Wrap<T> {
    type Target = T;
    fn deref(&self) -> &T {
        &self.inner
    }
}

pub fn take_ref(x: &i32) -> i32 {
    *x
}
pub fn take_mut(x: &mut i32) {
    *x = 1;
}

pub fn reborrow_mut_to_shared(x: &mut i32) -> i32 {
    take_ref(x)
}

pub fn reborrow_mut_arg(x: &mut i32) {
    take_mut(x);
    take_mut(x);
}

pub fn deref_coercion(w: &Wrap<i32>) -> i32 {
    take_ref(w)
}

pub fn double_ref(x: &&i32) -> i32 {
    take_ref(x)
}

pub fn ref_to_raw(x: &i32, y: &mut i32) {
    let a: *const i32 = x;
    let b: *mut i32 = y;
    let c: *const i32 = y;
}

pub fn mut_ptr_to_const(p: *mut u8) -> *const u8 {
    p
}

pub fn never_to_any(b: bool) -> i32 {
    let x: i32 = if b { 1 } else { loop {} };
    x
}

pub fn never_return() -> u64 {
    return 5;
}
