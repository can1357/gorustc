mod m {
    pub struct Both;       // type + value (unit struct)
    #[allow(non_snake_case)]
    pub fn Both2() {}
    pub struct Both2 {}    // value fn and type with same name
}
use m::Both2 as CHECK_B2;
use m::Both as CHECK_B;
fn main() {
    println!("CHECK_B2={}", std::any::type_name::<CHECK_B2>());
    println!("CHECK_B2V={}", std::any::type_name_of_val(&CHECK_B2));
    println!("CHECK_B={}", std::any::type_name::<CHECK_B>());
}
