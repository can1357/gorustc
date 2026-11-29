//# crate old 2015
pub struct OldS;
pub mod m { pub struct InM; }
#[macro_export]
macro_rules! old_path { () => { ::m::InM } }
//# crate main 2018 old
mod m { pub struct InM; }
use old::OldS as CHECK_O;
fn main() {
    println!("CHECK_O={}", std::any::type_name::<CHECK_O>());
    println!("CHECK_V={}", std::any::type_name_of_val(&old::old_path!()));
}
