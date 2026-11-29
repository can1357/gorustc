//# crate c1 2021
pub mod deep { pub struct D; pub fn dfn() {} }
//# crate c2 2021 c1
pub use c1::deep as d;
pub mod mid { pub use c1::deep::D as MidD; }
//# crate main 2021 c2 c1
use c2::d::dfn as CHECK_F;
use c2::mid::MidD as CHECK_M;
use c1::deep::D as CHECK_D;
fn main() {
    println!("CHECK_F={}", std::any::type_name_of_val(&CHECK_F));
    println!("CHECK_M={}", std::any::type_name::<CHECK_M>());
    println!("CHECK_D={}", std::any::type_name::<CHECK_D>());
}
