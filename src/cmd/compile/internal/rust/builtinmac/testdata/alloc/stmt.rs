// edition:2018
pub struct A;
unsafe impl std::alloc::GlobalAlloc for A {
    unsafe fn alloc(&self, _l: std::alloc::Layout) -> *mut u8 { std::ptr::null_mut() }
    unsafe fn dealloc(&self, _p: *mut u8, _l: std::alloc::Layout) {}
}
pub fn f() {
    #[global_allocator]
    static INNER: A = A;
}
