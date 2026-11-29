// Method probing through autoderef: Deref smart pointers (one and two
// levels), &&&T, raw pointers, and the receiver adjustments that result.
pub struct Inner {
    pub v: u32,
}
impl Inner {
    pub fn get(&self) -> u32 {
        self.v
    }
    pub fn set(&mut self, v: u32) {
        self.v = v;
    }
    pub fn into_v(self) -> u32 {
        self.v
    }
}
impl Copy for Inner {}
impl Clone for Inner {
    fn clone(&self) -> Inner {
        *self
    }
}
pub struct Ptr<T> {
    pub t: T,
}
impl<T> Deref for Ptr<T> {
    type Target = T;
    fn deref(&self) -> &T {
        &self.t
    }
}
impl<T> DerefMut for Ptr<T> {
    fn deref_mut(&mut self) -> &mut T {
        &mut self.t
    }
}
pub struct ROnly<T> {
    pub t: T,
}
impl<T> Deref for ROnly<T> {
    type Target = T;
    fn deref(&self) -> &T {
        &self.t
    }
}

pub fn through_refs(r: &&&Inner) -> u32 {
    r.get()
}
pub fn through_mut_ref(r: &mut &mut Inner) {
    r.set(3)
}
pub fn through_ptr(p: Ptr<Inner>) -> u32 {
    p.get()
}
pub fn through_ptr_mut(mut p: Ptr<Inner>) {
    p.set(4)
}
pub fn through_two_ptrs(p: Ptr<Ptr<Inner>>) -> u32 {
    p.get()
}
pub fn through_ref_ptr_ptr(p: &Ptr<ROnly<Inner>>) -> u32 {
    p.get()
}
pub fn by_value_through_ptr(p: Ptr<Inner>) -> u32 {
    p.into_v()
}
pub fn by_value_copy_through_refs(r: &&Inner) -> u32 {
    r.into_v()
}
pub fn field_through_ptr(mut p: Ptr<Ptr<Inner>>) -> u32 {
    p.v = 5;
    p.v
}
