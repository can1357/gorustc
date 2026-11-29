mod a {
    struct Private;
    pub struct Public;
    pub(crate) struct Crate;
    fn _use() { let _ = Private; }
}
mod b {
    struct Public;
    pub fn _u() { let _ = Public; }
}
use a::*;
use self::Public as CHECK_P;
use self::Crate as CHECK_C;
fn main() {
    println!("CHECK_P={}", std::any::type_name::<CHECK_P>());
    println!("CHECK_C={}", std::any::type_name::<CHECK_C>());
    b::_u();
}
