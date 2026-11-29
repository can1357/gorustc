mod m { pub trait Ext { fn ext(&self) -> u8 { 1 } } impl Ext for u8 {} pub struct U; }
use m::Ext as _;
use m::U as CHECK_U;
const _: () = ();
const _: u8 = 0;
fn main() {
    let _ = 1u8.ext();
    println!("CHECK_U={}", std::any::type_name::<CHECK_U>());
}
