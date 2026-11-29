mod m { #[derive(Debug)] pub enum Opt { Some(u8), None } }
use m::Opt::*;
use self::Some as CHECK_SOME;
fn main() {
    println!("CHECK_SOME={}", std::any::type_name_of_val(&CHECK_SOME));
    let _ = None;
}
