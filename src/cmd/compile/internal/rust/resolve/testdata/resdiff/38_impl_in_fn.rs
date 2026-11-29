struct S;
fn defines() {
    impl S { pub fn from_fn() -> u8 { 3 } }
}
mod m { pub struct T; impl T { pub fn x() {} } }
use m::T as CHECK_T;
fn main() {
    defines();
    let _ = S::from_fn();
    println!("CHECK_T={}", std::any::type_name::<CHECK_T>());
}
