//# crate mlib 2018
#[macro_export]
macro_rules! mk_fn { ($n:ident) => { pub fn $n() {} } }
pub mod reex { pub use crate::mk_fn as renamed_mk; }
//# crate main 2018 mlib
use mlib::reex::renamed_mk;
renamed_mk!(generated);
use self::generated as CHECK_G;
fn main() {
    println!("CHECK_G={}", std::any::type_name_of_val(&CHECK_G));
}
