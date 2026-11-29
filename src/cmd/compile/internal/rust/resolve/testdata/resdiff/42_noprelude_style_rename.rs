//# crate realname 2021
pub struct R;
//# crate main 2021 alias=realname
use alias::R as CHECK_R;
fn main() {
    println!("CHECK_R={}", std::any::type_name::<CHECK_R>());
}
