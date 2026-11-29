#[derive(Debug, Clone, Copy)]
pub enum Color { Red, Green(u8) }
pub mod uses { pub use crate::Color::Green as G; }
use uses::G as CHECK_G;
use self::Color as CHECK_C;
fn main() {
    println!("CHECK_G={}", std::any::type_name_of_val(&CHECK_G));
    println!("CHECK_C={}", std::any::type_name::<CHECK_C>());
    let _ = Color::Red;
}
