macro_rules! m { () => { struct First; } }
m!();
macro_rules! m { () => { struct Second; } }
m!();
mod inner {
    macro_rules! n { () => { pub struct InnerMac; } }
    n!();
}
use self::First as CHECK_A;
use self::Second as CHECK_B;
use inner::InnerMac as CHECK_C;
fn main() {
    println!("CHECK_A={}", std::any::type_name::<CHECK_A>());
    println!("CHECK_B={}", std::any::type_name::<CHECK_B>());
    println!("CHECK_C={}", std::any::type_name::<CHECK_C>());
}
