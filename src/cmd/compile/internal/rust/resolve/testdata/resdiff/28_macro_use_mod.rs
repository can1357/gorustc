#[macro_use]
mod macros {
    macro_rules! from_mod { () => { pub struct FromMod; } }
}
mod later { from_mod!(); }
use later::FromMod as CHECK_F;
fn main() {
    println!("CHECK_F={}", std::any::type_name::<CHECK_F>());
}
