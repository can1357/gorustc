#![feature(decl_macro)]
mod m {
    pub struct Helper;
    pub macro make($name:ident, $ctor:ident) {
        pub struct $name(Helper);
        pub fn $ctor() -> $name { $name(Helper) }
    }
}
struct Helper;
m::make!(Wrapped, ctor);
use self::Wrapped as CHECK_W;
fn main() {
    println!("CHECK_W={}", std::any::type_name::<CHECK_W>());
    let _w = ctor(); let _ = Helper;
}
