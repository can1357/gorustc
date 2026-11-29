mod m { pub struct U; pub struct Tup(pub u8); }
use m::U as CHECK_U;
use m::Tup as CHECK_T;
fn main() {
    println!("CHECK_U={}", std::any::type_name::<CHECK_U>());
    println!("CHECK_TV={}", std::any::type_name_of_val(&CHECK_T));
}
