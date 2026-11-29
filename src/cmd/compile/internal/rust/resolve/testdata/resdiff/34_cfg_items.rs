#[cfg(unix)] mod plat { pub struct P; }
#[cfg(not(unix))] mod plat { pub struct Other; }
#[cfg_attr(unix, path = "")]
mod x {}
use plat::P as CHECK_P;
fn main() {
    println!("CHECK_P={}", std::any::type_name::<CHECK_P>());
}
