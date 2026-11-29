fn a<T>(t: T) -> T { t }
fn b<T: Clone, U: Default + Copy>(t: &T, u: U) -> (T, U) { (t.clone(), u) }
fn c<T>(t: T) where T: Clone + Send, Vec<T>: Clone {}
fn d<T: ?Sized>(t: &T) {}
fn e<const N: usize>() -> usize { N }
fn g<const B: bool, T, const C: char>(t: T) {}
fn h<T = i32>() {}
