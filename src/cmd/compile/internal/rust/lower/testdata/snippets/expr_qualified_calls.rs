trait Tr { fn m(&self) -> i32; fn s() -> i32; }
impl Tr for i32 { fn m(&self) -> i32 { *self } fn s() -> i32 { 0 } }
fn f(x: i32) -> i32 {
    let a = <i32 as Tr>::m(&x);
    let b = Tr::m(&x);
    let c = i32::s();
    let d = <i32>::s();
    let e: Vec<u8> = Vec::<u8>::new();
    let g = <Vec<u8>>::new();
    let h = <[u8]>::len(&[1, 2]);
    let i = <i32 as Default>::default();
    let j = i32::default();
    let k = <i32 as Tr>::s();
    a + b + c + d + i + j + k
}
