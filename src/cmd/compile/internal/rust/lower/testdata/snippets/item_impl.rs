struct S<T>(T);
trait Tr { type A; fn f(&self) -> Self::A; const C: i32; }
impl<T> S<T> { fn new(t: T) -> Self { S(t) } const K: i32 = 1; }
impl<T: Clone> Tr for S<T> { type A = T; fn f(&self) -> T { self.0.clone() } const C: i32 = 2; }
impl Tr for i32 { type A = (); fn f(&self) {} const C: i32 = 0; }
unsafe impl<T: Send> Send for S<T> {}
impl<T> Drop for S<T> where T: Sized { fn drop(&mut self) {} }
