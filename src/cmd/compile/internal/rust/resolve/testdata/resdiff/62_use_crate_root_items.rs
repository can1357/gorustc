pub struct Root;
mod a { pub mod b { pub use crate::Root; pub use super::super::Root as R2; } }
use a::b::Root as CHECK_R;
use a::b::R2 as CHECK_R2;
fn main() {
    println!("CHECK_R={}", std::any::type_name::<CHECK_R>());
    println!("CHECK_R2={}", std::any::type_name::<CHECK_R2>());
}
