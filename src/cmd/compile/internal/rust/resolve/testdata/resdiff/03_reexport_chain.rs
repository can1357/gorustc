mod a { pub mod inner { pub struct Deep; pub fn deep() {} } }
mod b { pub use crate::a::inner::*; }
mod c { pub use crate::b::Deep as Renamed; pub use crate::b::deep; }
use c::Renamed as CHECK_R;
use c::deep as CHECK_D;
fn main() {
    println!("CHECK_R={}", std::any::type_name::<CHECK_R>());
    println!("CHECK_D={}", std::any::type_name_of_val(&CHECK_D));
}
