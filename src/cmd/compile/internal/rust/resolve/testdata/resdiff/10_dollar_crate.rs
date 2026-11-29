//# crate lib1 2021
pub struct Target;
#[macro_export]
macro_rules! get { () => { $crate::Target } }
#[macro_export]
macro_rules! ty_of { () => { $crate::Target } }
//# crate main 2021 lib1
pub struct Target;
type Local = lib1::ty_of!();
use self::Local as CHECK_L;
fn main() {
    println!("CHECK_L={}", std::any::type_name::<CHECK_L>());
    println!("CHECK_V={}", std::any::type_name_of_val(&lib1::get!()));
}
