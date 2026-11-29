//# crate main 2018
mod a { pub struct S; }
mod c {
    use crate::a::S;
    pub struct Local;
    pub mod d { pub use super::Local as L; }
    pub type T = S;
}
use self::c::d::L as CHECK_L;
use crate::a::S as CHECK_S;
fn main() {
    println!("CHECK_L={}", std::any::type_name::<CHECK_L>());
    println!("CHECK_S={}", std::any::type_name::<CHECK_S>());
}
