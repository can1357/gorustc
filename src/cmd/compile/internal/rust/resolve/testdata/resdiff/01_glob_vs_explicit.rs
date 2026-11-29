mod a { pub struct S; pub fn f() {} }
mod b { pub struct S; pub fn f() {} }
use a::*;
use b::S;
use S as CHECK_S;
use f as CHECK_F;
fn main() {
    println!("CHECK_S={}", std::any::type_name::<CHECK_S>());
    println!("CHECK_F={}", std::any::type_name_of_val(&CHECK_F));
}
