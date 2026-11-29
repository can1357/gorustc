mod a { pub struct X; }
mod b { pub use crate::a::X; }
mod c { pub use crate::a::X; }
use b::*;
use c::*;
use self::X as CHECK_X;
fn main() {
    println!("CHECK_X={}", std::any::type_name::<CHECK_X>());
}
