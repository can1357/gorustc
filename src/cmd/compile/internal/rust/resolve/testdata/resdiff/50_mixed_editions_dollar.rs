//# crate ml 2015
pub mod helpers { pub fn h() {} }
#[macro_export]
macro_rules! call_h { () => { $crate::helpers::h } }
//# crate main 2024 ml
fn main() {
    println!("CHECK_H={}", std::any::type_name_of_val(&ml::call_h!()));
}
