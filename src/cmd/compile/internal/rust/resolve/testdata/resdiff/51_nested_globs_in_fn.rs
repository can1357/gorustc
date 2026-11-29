mod m { pub mod n { pub struct N; } }
fn get() -> &'static str {
    use m::n::*;
    std::any::type_name::<N>()
}
use m::n::N as CHECK_N;
fn main() {
    let _ = get();
    println!("CHECK_N={}", std::any::type_name::<CHECK_N>());
}
