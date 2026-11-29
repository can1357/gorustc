mod m {
    macro_rules! hidden { () => { pub struct H1; } }
    hidden!();
}
macro_rules! hidden { () => { pub struct H2; } }
hidden!();
use m::H1 as CHECK_1;
use self::H2 as CHECK_2;
fn main() {
    println!("CHECK_1={}", std::any::type_name::<CHECK_1>());
    println!("CHECK_2={}", std::any::type_name::<CHECK_2>());
}
