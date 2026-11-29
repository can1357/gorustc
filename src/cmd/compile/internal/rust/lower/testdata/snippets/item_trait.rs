trait A {}
trait B: A + Clone { type T; type U: Copy + Default; const N: usize; const M: i32 = 3; fn f(&self); fn g(&self) -> i32 { 1 } fn h<X>(x: X) where X: A; }
unsafe trait C {}
trait D<T = Self> where T: Clone { fn d(t: T) -> T; }
trait E { fn e(&self, _: i32, named: u8); fn f(_: i32, _: u8) where Self: Sized {} }
