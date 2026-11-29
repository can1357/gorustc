//# crate dep 2021
pub struct Thing;
pub fn func() {}
pub mod sub { pub struct Inner; }
//# crate main 2018 dep
extern crate dep as renamed;
use renamed::Thing as CHECK_T;
use renamed::sub::Inner as CHECK_I;
use ::dep::func as CHECK_F;
fn main() {
    println!("CHECK_T={}", std::any::type_name::<CHECK_T>());
    println!("CHECK_I={}", std::any::type_name::<CHECK_I>());
    println!("CHECK_F={}", std::any::type_name_of_val(&CHECK_F));
}
