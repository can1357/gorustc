#[derive(Debug)]
struct Vec;
mod m { pub fn drop(_: u8) {} }
use m::drop as CHECK_D;
use self::Vec as CHECK_V;
use std::vec::Vec as CHECK_SV;
fn main() {
    println!("CHECK_V={}", std::any::type_name::<CHECK_V>());
    println!("CHECK_D={}", std::any::type_name_of_val(&CHECK_D));
    println!("CHECK_SV={}", std::any::type_name::<CHECK_SV<u8>>());
}
