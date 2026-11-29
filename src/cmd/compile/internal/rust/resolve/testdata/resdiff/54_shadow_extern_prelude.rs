//# crate shadow 2021
pub struct FromCrate;
//# crate main 2021 shadow
mod shadow { pub struct FromMod; }
use shadow::FromMod as CHECK_M;
use ::shadow::FromCrate as CHECK_C;
fn main() {
    println!("CHECK_M={}", std::any::type_name::<CHECK_M>());
    println!("CHECK_C={}", std::any::type_name::<CHECK_C>());
}
