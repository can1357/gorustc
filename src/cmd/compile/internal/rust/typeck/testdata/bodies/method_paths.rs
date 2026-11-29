// Type-relative and qualified paths: `Type::f`, `<T as Tr>::f`, `Tr::f(x)`,
// `T::f` on params, associated consts (inherent, trait, generic).
pub struct P {
    pub x: u32,
}
impl P {
    pub const ORIGIN: P = P { x: 0 };
    pub const SIZE: u32 = 4;
    pub fn new(x: u32) -> P {
        P { x }
    }
    pub fn get(&self) -> u32 {
        self.x
    }
}
pub trait Shape {
    const SIDES: u32;
    const NAME_LEN: u32 = 3;
    fn area(&self) -> u32;
    fn unit() -> Self;
}
impl Shape for P {
    const SIDES: u32 = 4;
    fn area(&self) -> u32 {
        self.x
    }
    fn unit() -> P {
        P { x: 1 }
    }
}
pub enum E {
    A(u32),
    B,
}

pub fn type_assoc_fn() -> u32 {
    P::new(3).get()
}
pub fn inherent_method_as_path(p: &P) -> u32 {
    P::get(p)
}
pub fn trait_method_qualified(p: &P) -> u32 {
    <P as Shape>::area(p)
}
pub fn trait_method_by_trait(p: &P) -> u32 {
    Shape::area(p)
}
pub fn trait_static_via_type() -> P {
    P::unit()
}
pub fn trait_static_inferred() -> P {
    Shape::unit()
}
pub fn generic_static<T: Shape>() -> T {
    T::unit()
}
pub fn inherent_consts() -> u32 {
    P::ORIGIN.x + P::SIZE
}
pub fn trait_consts() -> u32 {
    P::SIDES + <P as Shape>::NAME_LEN
}
pub fn generic_consts<T: Shape>() -> u32 {
    T::SIDES + <T as Shape>::NAME_LEN
}
pub fn variant_ctor() -> E {
    E::A(1)
}
pub fn self_alias_path() -> u32 {
    <P>::SIZE
}
