mod a {
    #[macro_export]
    macro_rules! exported { () => { pub struct FromExport; } }
}
crate::exported!();
mod b { crate::exported!(); }
use self::FromExport as CHECK_E;
use b::FromExport as CHECK_BE;
fn main() {
    println!("CHECK_E={}", std::any::type_name::<CHECK_E>());
    println!("CHECK_BE={}", std::any::type_name::<CHECK_BE>());
}
