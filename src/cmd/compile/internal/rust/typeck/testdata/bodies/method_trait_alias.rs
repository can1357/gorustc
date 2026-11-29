// Method lookup through a trait alias in scope: the aliased traits' items
// are candidates (rustc assemble_extension_candidates_for_trait).
pub mod m {
    pub trait Shape {
        fn area(&self) -> u32;
    }
    pub trait Named {
        fn id(&self) -> u8;
    }
    pub trait Both = Shape + Named;
    pub struct Sq(pub u32);
    impl Shape for Sq {
        fn area(&self) -> u32 {
            self.0 * self.0
        }
    }
    impl Named for Sq {
        fn id(&self) -> u8 {
            1
        }
    }
}

use m::Both;

pub fn via_alias(s: &m::Sq) -> u32 {
    s.area() + s.id() as u32
}
