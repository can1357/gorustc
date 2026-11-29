mod a { #[macro_export] macro_rules! gm { () => { struct ViaExport; } } }
mod b {
    pub mod c { pub struct C; }
    pub use self::c::*;
}
use b::*;
gm!();
use self::C as CHECK_C;
use self::ViaExport as CHECK_V;
fn main() {
    println!("CHECK_C={}", std::any::type_name::<CHECK_C>());
    println!("CHECK_V={}", std::any::type_name::<CHECK_V>());
}
