//# crate mac 2021
#[macro_export]
macro_rules! make { ($n:ident) => { pub struct $n; } }
#[macro_export]
macro_rules! other { () => { 1 } }
pub struct Marker;
//# crate main 2021 mac
#[macro_use(make)]
extern crate mac;
make!(Made);
use self::Made as CHECK_M;
use mac::Marker as CHECK_K;
fn main() {
    println!("CHECK_M={}", std::any::type_name::<CHECK_M>());
    println!("CHECK_K={}", std::any::type_name::<CHECK_K>());
    let _ = mac::other!();
}
