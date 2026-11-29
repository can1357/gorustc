#![feature(impl_trait_in_assoc_type, type_alias_impl_trait)]
trait Tr { type It: Iterator<Item = u8>; fn it(&self) -> Self::It; }
struct S;
impl Tr for S { type It = impl Iterator<Item = u8>; fn it(&self) -> Self::It { std::iter::empty() } }
type Opaque = impl Sized;
#[define_opaque(Opaque)]
fn mk() -> Opaque { 1 }
