trait Tr {
    fn items(&self) -> impl Iterator<Item = i32>;
    async fn get(&self) -> i32;
    fn boxed(&self) -> impl Sized { 1 }
}
struct S;
impl Tr for S {
    fn items(&self) -> impl Iterator<Item = i32> { std::iter::empty() }
    async fn get(&self) -> i32 { 1 }
}
