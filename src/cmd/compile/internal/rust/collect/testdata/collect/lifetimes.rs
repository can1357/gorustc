
// Erased early-bound lifetime parameters (ty.Generics.OwnLifetimes).

#[rustc_dump_generics]
pub struct Two<'a, 'b, T> {
    pub a: &'a T,
    pub b: &'b T,
}

#[rustc_dump_generics]
pub trait WithLt<'a> {
    #[rustc_dump_generics]
    type Gat<'x, U>;
    #[rustc_dump_generics]
    fn late<'y>(&self, y: &'y u8);
    #[rustc_dump_generics]
    fn early<'y>(&self) -> &'y u8;
}

#[rustc_dump_generics]
impl<'a, 'c, T> WithLt<'a> for Two<'a, 'c, T> {
    type Gat<'x, U> = (&'x u8, U);
    #[rustc_dump_generics]
    fn late<'y>(&self, y: &'y u8) {}
    fn early<'y>(&self) -> &'y u8 {
        loop_forever()
    }
}

pub fn loop_forever<T>() -> T {
    loop_forever()
}

#[rustc_dump_generics]
pub fn late_only<'a>(x: &'a u8) -> &'a u8 {
    x
}

#[rustc_dump_generics]
pub fn bound_early<'a, T: 'a>(x: &'a T) {}

#[rustc_dump_generics]
pub fn output_only<'a>() -> &'a u8 {
    loop_forever()
}

#[rustc_dump_generics]
pub fn where_early<'a, 'b, 'c>(x: &'a u8, y: &'b u8, z: &'c u8)
where
    'a: 'b,
{
}

#[rustc_dump_generics]
pub type Alias<'a, T> = &'a T;

pub trait Marker {}

#[rustc_dump_generics]
impl Marker for &Two<'_, '_, u8> {}

#[rustc_dump_clauses]
pub fn lt_only<'a, 'b, T: 'a>(x: &'a T, y: &'b u8)
where
    &'a T: 'b,
    Option<T>:,
{
}
