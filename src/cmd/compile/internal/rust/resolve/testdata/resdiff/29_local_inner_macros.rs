//# crate lm 2018
#[macro_export(local_inner_macros)]
macro_rules! outer { () => { helper!() } }
#[macro_export]
#[doc(hidden)]
macro_rules! helper { () => { $crate::Helped } }
pub struct Helped;
//# crate main 2018 lm
use lm::outer;
fn main() {
    println!("CHECK_H={}", std::any::type_name_of_val(&outer!()));
}
