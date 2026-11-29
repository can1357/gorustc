mod a { pub use crate::b::*; pub struct InA; }
mod b { pub use crate::a::*; pub struct InB; }
use a::InB as CHECK_AB;
use b::InA as CHECK_BA;
fn main() {
    println!("CHECK_AB={}", std::any::type_name::<CHECK_AB>());
    println!("CHECK_BA={}", std::any::type_name::<CHECK_BA>());
}
