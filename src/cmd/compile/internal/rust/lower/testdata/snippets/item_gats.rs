trait Lend { type Item<T> where T: Clone; type Ref<'a>: Copy where Self: 'a; fn lend<T: Clone>(&self, t: T) -> Self::Item<T>; }
struct S;
impl Lend for S { type Item<T> = Vec<T> where T: Clone; type Ref<'a> = &'a S; fn lend<T: Clone>(&self, t: T) -> Vec<T> { vec![t] } }
