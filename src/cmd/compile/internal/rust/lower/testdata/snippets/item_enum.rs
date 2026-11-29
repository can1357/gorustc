enum A { X, Y, Z }
enum B { X = 1, Y = 5, Z }
#[repr(u8)]
enum C { X = 1 << 2, Y = 'a' as u8 }
enum D<T> { Some(T), None, Pair { a: T, b: T } }
enum E where Self: Sized { V }
enum Empty {}
