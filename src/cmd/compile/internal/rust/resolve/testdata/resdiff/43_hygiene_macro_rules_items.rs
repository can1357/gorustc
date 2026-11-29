macro_rules! def_struct { ($n:ident) => { struct $n; struct Fixed; } }
def_struct!(Named);
use self::Named as CHECK_N;
use self::Fixed as CHECK_F;
fn main() {
    println!("CHECK_N={}", std::any::type_name::<CHECK_N>());
    println!("CHECK_F={}", std::any::type_name::<CHECK_F>());
}
