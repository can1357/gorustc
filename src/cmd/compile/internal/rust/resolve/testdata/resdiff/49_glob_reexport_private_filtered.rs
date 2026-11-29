mod a { pub struct Pub; struct Priv; pub(crate) fn pcrate() {} fn _x() { let _ = Priv; } }
pub mod b { pub use crate::a::*; }
use b::Pub as CHECK_P;
use b::pcrate as CHECK_C;
fn main() {
    println!("CHECK_P={}", std::any::type_name::<CHECK_P>());
    println!("CHECK_C={}", std::any::type_name_of_val(&CHECK_C));
}
