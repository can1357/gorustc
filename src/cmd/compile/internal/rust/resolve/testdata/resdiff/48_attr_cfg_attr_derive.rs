#[cfg_attr(all(), derive(Debug, PartialEq))]
struct S(u8);
#[cfg_attr(any(), derive(Clone))]
struct T;
use self::S as CHECK_S;
fn main() {
    println!("CHECK_S={}", std::any::type_name::<CHECK_S>());
    let _ = S(1) == S(2); let _ = T;
}
