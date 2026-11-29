mod m {
    pub trait Tr { fn method(&self) {} type Assoc; }
    pub struct S;
    impl Tr for S { type Assoc = u8; }
}
use m::Tr as CHECK_T;
use m::S as CHECK_S;
fn main() {
    use m::Tr as _;
    m::S.method();
    println!("CHECK_T={}", std::any::type_name::<dyn CHECK_T<Assoc = u8>>());
    println!("CHECK_S={}", std::any::type_name::<CHECK_S>());
}
