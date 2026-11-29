pub struct T(pub i32, pub u8);
pub enum V { X(i32, u64), Y }
pub fn main() -> (fn(i32, u8) -> T, fn(i32, u64) -> V) { (T, V::X) }
