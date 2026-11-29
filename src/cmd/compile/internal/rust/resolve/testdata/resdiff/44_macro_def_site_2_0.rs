#![feature(decl_macro)]
pub struct Outer;
mod defs {
    pub struct Outer;
    pub macro mk($n:ident) { pub struct $n(pub Outer); }
}
defs::mk!(Picked);
use self::Picked as CHECK_P;
fn main() {
    println!("CHECK_P={}", std::any::type_name::<CHECK_P>());
}
