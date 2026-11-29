//# crate dep15 2021
pub struct D15;
//# crate main 2015 dep15
extern crate dep15;
mod m { pub use dep15::D15 as Viaroot; }
use m::Viaroot as CHECK_V;
use dep15::D15 as CHECK_D;
fn main() {
    println!("CHECK_V={}", std::any::type_name::<CHECK_V>());
    println!("CHECK_D={}", std::any::type_name::<CHECK_D>());
}
