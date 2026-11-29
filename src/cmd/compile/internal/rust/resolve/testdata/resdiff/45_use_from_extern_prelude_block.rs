//# crate ep 2021
pub struct Ep;
//# crate main 2021 ep
mod ep { pub struct LocalEp; }
fn main() {
    use ep::LocalEp;
    let _ = LocalEp;
    println!("CHECK_E={}", std::any::type_name::<CHECK_E>());
}
use ::ep::Ep as CHECK_E;
