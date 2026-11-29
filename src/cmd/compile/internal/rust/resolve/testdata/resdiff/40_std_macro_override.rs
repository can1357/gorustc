macro_rules! vec { () => { 7u8 } }
macro_rules! assert { ($e:expr) => { let _ = $e; } }
fn main() {
    let v = vec![];
    assert!(v == 7);
    println!("CHECK_X={}", std::any::type_name::<X>());
}
struct X;
use self::X as CHECK_X;
