trait Tr { type A; type B: Tr; const C: usize; }
impl Tr for u8 { type A = i32; type B = u8; const C: usize = 1; }
fn f<T: Tr>(a: <T as Tr>::A, b: T::A, c: <T::B as Tr>::A, d: <<T as Tr>::B as Tr>::B) {}
fn g<T: Iterator>(x: T::Item, y: Option<<T as Iterator>::Item>) {}
struct S<T: Tr> { a: T::A, b: [u8; <u8 as Tr>::C] }
