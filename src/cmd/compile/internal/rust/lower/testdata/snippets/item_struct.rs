struct A;
struct B(i32, pub u8);
struct C { x: i32, pub y: String, pub(crate) z: Vec<u8> }
struct D<T> { t: T }
struct E<T: Clone, U = i32> where T: Send { t: T, u: U }
struct F<T>(T) where T: Copy;
struct G<const N: usize> { a: [u8; N] }
struct H {}
