mod a { pub mod b { pub struct S; pub fn f() {} } }
use a::b::{self, S as CHECK_S};
use b::f as CHECK_F;
use a::{b::{self as BB}};
use BB::S as CHECK_BS;
fn main() {
    println!("CHECK_S={}", std::any::type_name::<CHECK_S>());
    println!("CHECK_F={}", std::any::type_name_of_val(&CHECK_F));
    println!("CHECK_BS={}", std::any::type_name::<CHECK_BS>());
}
