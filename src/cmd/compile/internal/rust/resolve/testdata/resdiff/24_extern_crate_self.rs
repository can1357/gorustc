extern crate self as myself;
pub struct Me;
mod m { pub use myself::Me as M2; }
use m::M2 as CHECK_M;
fn main() {
    println!("CHECK_M={}", std::any::type_name::<CHECK_M>());
}
