
// Generic ADTs: where-clauses, defaults, const generics, ctors, discriminants.

#[rustc_dump_generics]
#[rustc_dump_clauses]
pub struct Plain;
//~ adt Plain: struct [ctor] {Plain+0()}
//~ type_of Plain: Plain
//~ type_of Plain::{constructor#0}: Plain

#[rustc_dump_generics]
#[rustc_dump_clauses]
pub struct Pair<'a, T: Clone + ?Sized, const N: usize = 3, U = u8>
where
    U: Debug,
{
    pub x: &'a T,
    pub u: U,
    pub a: [U; N],
}
//~ adt Pair: struct [] {Pair+0(x: &T, u: U, a: [U; N])}
//~ type_of Pair: Pair<T, N, U>
//~ type_of Pair::U: u8
//~ type_of Pair::N: usize
//~ type_of Pair::a: [U; N]

#[rustc_dump_generics]
#[rustc_dump_clauses]
pub struct Tuple<T, U>(pub T, U)
where
    T: Copy;
//~ adt Tuple: struct [ctor] {Tuple+0(0: T, 1: U)}
//~ type_of Tuple::{constructor#0}: fn(T, U) -> Tuple<T, U> {Tuple::<T, U>}
//~ fn_sig Tuple::{constructor#0}: fn(T, U) -> Tuple<T, U>

#[rustc_dump_clauses]
pub enum E<T: Iterator, const B: bool>
where
    T::Item: Copy,
{
    A,
    B(T, Option<T::Item>),
    C { f: [T::Item; 2] },
}
//~ adt E: enum [] {A+0() | B+1(0: T, 1: Option<<T as Iterator>::Item>) | C+2(f: [<T as Iterator>::Item; 2])}
//~ type_of E::B::{constructor#0}: fn(T, Option<<T as Iterator>::Item>) -> E<T, B> {E::<T, B>::B}
//~ type_of E::A::{constructor#0}: E<T, B>
//~ type_of E::C::f: [<T as Iterator>::Item; 2]

pub enum Discr {
    A = 10,
    B,
    C = 20,
    D,
    E,
}
//~ adt Discr: enum [] {A=Discr::A::{constant#0}() | B+1() | C=Discr::C::{constant#0}() | D+1() | E+2()}
//~ type_of Discr::A::{constant#0}: isize

#[repr(u8)]
pub enum Repr8 {
    A = 1,
    B,
}
//~ type_of Repr8::A::{constant#0}: u8

#[rustc_dump_clauses]
#[rustc_dump_generics]
pub union U<T: Copy, S: Copy = T> {
    pub a: T,
    pub b: S,
}
//~ adt U: union [] {U+0(a: T, b: S)}

#[rustc_dump_clauses]
pub struct Unsized<T: ?Sized>(T);

#[rustc_dump_clauses]
pub struct PointeeOnly<T: PointeeSized>(*const T);

#[rustc_dump_clauses]
pub struct Meta<T: MetaSized>(*const T);

#[rustc_dump_clauses]
pub struct WhereRelax<T>(*const T)
where
    T: ?Sized;

#[rustc_dump_clauses]
pub struct Recursive<T> {
    pub next: Option<Box<Recursive<T>>>,
    pub t: T,
}
//~ type_of Recursive::next: Option<Box<Recursive<T>>>

#[rustc_dump_clauses]
pub struct DefaultRefersEarlier<T, U = Option<T>, const N: usize = 4>(T, U);
//~ type_of DefaultRefersEarlier::U: Option<T>
//~ const_param_default DefaultRefersEarlier::N: 4

#[rustc_dump_clauses]
pub struct Phantom<T>(PhantomData<T>);
//~ adt PhantomData: struct [ctor phantom] {PhantomData+0()}
//~ adt Box: struct [ctor box] repr(align=0 pack=0 flags=0x8) {Box+0(0: Unique<T>)}

pub struct Named {
    pub a: u8,
    pub b: (u16, i32),
    pub c: fn(u8) -> !,
    pub d: *mut [char],
    pub e: &'static str,
}
//~ type_of Named::b: (u16, i32)
//~ type_of Named::c: fn(u8) -> !
//~ type_of Named::d: *mut [char]
//~ type_of Named::e: &str

#[rustc_dump_clauses]
pub struct HigherRanked<F>(F)
where
    F: for<'a> Fn(&'a u8) -> &'a u8;

#[rustc_dump_clauses]
pub struct ArrayBound<T, const N: usize>([T; N])
where
    [T; N]: Copy;


pub struct DefBlock<const N: usize = { 3 }, const B: bool = { true }>;
//~ type_of DefBlock::{constant#0}: usize
//~ type_of DefBlock::{constant#1}: bool
