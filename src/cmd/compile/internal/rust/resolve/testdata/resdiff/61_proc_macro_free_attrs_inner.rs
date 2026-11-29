#![allow(dead_code)]
#![warn(unused)]
mod m {
    #![allow(unused_imports)]
    pub struct Inner;
}
use m::Inner as CHECK_I;
fn main() {
    println!("CHECK_I={}", std::any::type_name::<CHECK_I>());
}
