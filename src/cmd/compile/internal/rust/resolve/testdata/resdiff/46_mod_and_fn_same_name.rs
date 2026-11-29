mod thing { pub struct Inside; }
fn thing() -> u8 { 9 }
use thing::Inside as CHECK_I;
use self::thing as CHECK_T;
fn main() {
    println!("CHECK_I={}", std::any::type_name::<CHECK_I>());
    println!("CHECK_TV={}", std::any::type_name_of_val(&CHECK_T));
}
