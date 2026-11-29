enum E { A(u8), B(u16) }
mod m { pub enum F { X(i32), Y } }
use E::*;
use m::F::{self as CHECK_F, X as CHECK_X};
use A as CHECK_A;
fn main() {
    println!("CHECK_A={}", std::any::type_name_of_val(&CHECK_A));
    println!("CHECK_F={}", std::any::type_name::<CHECK_F>());
    println!("CHECK_X={}", std::any::type_name_of_val(&CHECK_X));
    let _ = B(1); let _ = m::F::Y;
}
