//# crate md 2021
#[macro_export]
macro_rules! dep_mac { () => { pub struct DepMade; } }
//# crate main 2021 md
use md::*;
dep_mac!();
use self::DepMade as CHECK_D;
fn main() {
    println!("CHECK_D={}", std::any::type_name::<CHECK_D>());
}
