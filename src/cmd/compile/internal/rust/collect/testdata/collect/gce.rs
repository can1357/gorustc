#![feature(generic_const_exprs)]

// generic_const_exprs: anonymous constants see their parent's generics and
// items get a ConstEvaluatable clause for each one in their clauses,
// impl header and fn signature.

#[lang = "add"]
pub trait Add<Rhs = Self> {
    type Output;
    fn add(self, rhs: Rhs) -> Self::Output;
}
#[lang = "mul"]
pub trait Mul<Rhs = Self> {
    type Output;
    fn mul(self, rhs: Rhs) -> Self::Output;
}
#[lang = "div"]
pub trait Div<Rhs = Self> {
    type Output;
    fn div(self, rhs: Rhs) -> Self::Output;
}
impl Add for usize {
    type Output = usize;
    fn add(self, rhs: usize) -> usize { gce_loop() }
}
impl Mul for usize {
    type Output = usize;
    fn mul(self, rhs: usize) -> usize { gce_loop() }
}
impl Div for usize {
    type Output = usize;
    fn div(self, rhs: usize) -> usize { gce_loop() }
}
pub fn gce_loop<T>() -> T { gce_loop() }
pub trait Gce {}
impl Gce for u8 {}

#[rustc_dump_generics]
#[rustc_dump_clauses]
pub fn plus<const N: usize>(a: [u8; N + 1]) -> [u8; N * 2] { gce_loop() }

#[rustc_dump_clauses]
pub fn halve<T: Gce, const N: usize>(t: T)
where
    [(); N / 2]:,
{
}

#[rustc_dump_clauses]
pub struct Arr<T, const N: usize>
where
    [T; N + 1]:,
{
    a: [T; N + 1],
}

pub struct Wrap<const N: usize>;

pub trait Tr<const N: usize> {
    #[rustc_dump_clauses]
    fn get(&self) -> [u8; N * 2];
}

// The anon consts of the trait ref and of the method signature.
#[rustc_dump_generics]
#[rustc_dump_clauses]
impl<const N: usize> Tr<{ N + 1 }> for Wrap<N> {
    #[rustc_dump_clauses]
    fn get(&self) -> [u8; { N + 1 } * 2] { gce_loop() }
}

// A const parameter default sees only the parameters before it, under the
// item's predicates; a use of the default needs no ConstEvaluatable clause.
#[rustc_dump_generics]
#[rustc_dump_clauses]
pub struct Dflt<T: Gce, const N: usize, const M: usize = { N + 1 }>(T);
//~ generics Dflt::{constant#0}: parent=none has_self=false [T, const N]
//~ predicates Dflt::{constant#0}: TraitClause(<T as Sized>, polarity:Positive); ConstArgHasType(N, usize); TraitClause(<T as Gce>, polarity:Positive)

#[rustc_dump_clauses]
pub fn use_dflt<const N: usize>(d: Dflt<u8, N>)
where
    [(); N + 1]:,
{
}
