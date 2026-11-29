// Array-to-slice unsizing in method probes, method turbofish and
// inferred method generics, `*mut` to `*const` receivers.
pub trait SliceExt {
    fn first_or(&self, d: u32) -> u32;
    fn set_first(&mut self, v: u32);
}
impl SliceExt for [u32] {
    fn first_or(&self, d: u32) -> u32 {
        d
    }
    fn set_first(&mut self, v: u32) {
        self[0] = v;
    }
}
pub trait Conv<T> {
    fn conv(&self) -> T;
}
impl Conv<u64> for u32 {
    fn conv(&self) -> u64 {
        0
    }
}
impl Conv<u8> for u32 {
    fn conv(&self) -> u8 {
        0
    }
}
pub struct W {
    pub n: u32,
}
impl W {
    pub fn cast<T>(&self, t: T) -> T {
        t
    }
    pub fn pick<A, B>(&self, a: A, b: B) -> B {
        b
    }
    pub fn make<T: Conv<u64>>(&self, t: T) -> u64 {
        t.conv()
    }
}
pub trait ConstPtr {
    fn addr(self) -> u32;
}
impl ConstPtr for *const u8 {
    fn addr(self) -> u32 {
        0
    }
}

pub fn array_shared(a: [u32; 3]) -> u32 {
    a.first_or(1)
}
pub fn array_mut(mut a: [u32; 2]) {
    a.set_first(5)
}
pub fn array_through_ref(a: &[u32; 4]) -> u32 {
    a.first_or(2)
}
pub fn turbofish_one(w: &W) -> u8 {
    w.cast::<u8>(3)
}
pub fn turbofish_infer_hole(w: &W) -> u16 {
    w.pick::<bool, _>(true, 7u16)
}
pub fn inferred_generic(w: W) -> i64 {
    w.cast(1)
}
pub fn trait_param_selected_by_annotation(x: u32) -> u64 {
    let y: u64 = x.conv();
    y
}
pub fn bounded_method_generic(w: &W) -> u64 {
    w.make(1u32)
}
pub fn mut_ptr_to_const(p: *mut u8) -> u32 {
    p.addr()
}
