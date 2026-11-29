mod m { pub struct Real; pub type Alias = Real; }
use m::Alias as CHECK_A;
use m::Real as CHECK_R;
fn main() {
    println!("CHECK_A={}", std::any::type_name::<CHECK_A>());
    println!("CHECK_R={}", std::any::type_name::<CHECK_R>());
}
