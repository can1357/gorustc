//# crate main 2015
mod a { pub struct S; pub mod b { pub fn f() {} } }
mod c {
    use a::S;           // crate-relative in 2015
    pub use a::b::f;
    pub type T = S;
}
use c::f as CHECK_F;
use a::S as CHECK_S;
use ::a::b as CHECK_B;
fn main() {
    println!("CHECK_F={}", std::any::type_name_of_val(&CHECK_F));
    println!("CHECK_S={}", std::any::type_name::<CHECK_S>());
    println!("CHECK_BF={}", std::any::type_name_of_val(&CHECK_B::f));
}
