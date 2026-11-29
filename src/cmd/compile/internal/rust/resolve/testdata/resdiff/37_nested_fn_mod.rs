fn helper() {}
mod m {
    pub fn helper() {}
    pub mod n {
        pub fn call() { super::helper(); crate::helper(); }
    }
}
use m::helper as CHECK_H;
use m::n::call as CHECK_C;
fn main() {
    println!("CHECK_H={}", std::any::type_name_of_val(&CHECK_H));
    println!("CHECK_C={}", std::any::type_name_of_val(&CHECK_C));
    helper();
}
