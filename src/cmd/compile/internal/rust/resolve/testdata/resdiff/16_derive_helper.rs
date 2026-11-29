#[derive(Debug, Clone, Default, PartialEq)]
enum E { #[default] A, B }
#[derive(Debug)]
struct S { #[allow(dead_code)] x: u8 }
use self::E as CHECK_E;
fn main() {
    println!("CHECK_E={}", std::any::type_name::<CHECK_E>());
    let _ = E::default() == E::B; println!("{:?}", S { x: 1 }.x);
}
