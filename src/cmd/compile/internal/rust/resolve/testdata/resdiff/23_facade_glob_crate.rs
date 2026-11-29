//# crate base1 2021
pub struct Core1;
pub mod inner { pub fn innerf() {} }
#[macro_export]
macro_rules! base_mac { () => { 42 } }
//# crate facade 2021 base1
pub use base1::*;
//# crate main 2021 facade
use facade::Core1 as CHECK_C;
use facade::inner::innerf as CHECK_I;
fn main() {
    println!("CHECK_C={}", std::any::type_name::<CHECK_C>());
    println!("CHECK_I={}", std::any::type_name_of_val(&CHECK_I));
    let _ = facade::base_mac!();
}
