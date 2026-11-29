mod d { pub use std::fmt::Debug as Dbg; }
#[derive(d::Dbg, ::core::clone::Clone, std::hash::Hash)]
struct S;
use self::S as CHECK_S;
fn main() {
    println!("CHECK_S={}", std::any::type_name::<CHECK_S>());
}
