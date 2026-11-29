mod a {
    pub struct A;
    pub mod b {
        pub mod c {
            pub use super::super::A as Up;
            pub use self::super::B2 as Side;
        }
        pub struct B2;
    }
}
use a::b::c::Up as CHECK_UP;
use a::b::c::Side as CHECK_SIDE;
fn main() {
    println!("CHECK_UP={}", std::any::type_name::<CHECK_UP>());
    println!("CHECK_SIDE={}", std::any::type_name::<CHECK_SIDE>());
}
