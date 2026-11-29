mod a { pub struct T; pub fn g() {} }
use a::*;
struct T;
fn g() {}
use self::T as CHECK_T;
use self::g as CHECK_G;
fn main() {
    println!("CHECK_T={}", std::any::type_name::<CHECK_T>());
    println!("CHECK_G={}", std::any::type_name_of_val(&CHECK_G));
}
