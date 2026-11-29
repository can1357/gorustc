
// Functions: signatures, impl Trait in argument and return position, async
// fns, fn pointers, extern items, closures.

#[rustc_dump_clauses]
#[rustc_dump_generics]
pub fn generic<T: Clone, const N: usize>(t: T, a: [T; N]) -> (T, usize)
where
    T: Debug,
{
    loop_forever()
}
//~ fn_sig generic: fn(T, [T; N]) -> (T, usize)
//~ type_of generic: fn(T, [T; N]) -> (T, usize) {generic::<T, N>}

pub fn loop_forever<T>() -> T {
    loop_forever()
}

#[rustc_dump_clauses]
#[rustc_dump_generics]
pub fn arg_impl(x: impl Iterator<Item = u8> + Clone, y: impl Debug) -> u8 {
    loop_forever()
}
//~ fn_sig arg_impl: fn(impl Iterator<Item = u8> + Clone, impl Debug) -> u8

#[rustc_dump_clauses]
#[rustc_dump_generics]
pub fn ret_impl<T: Copy>(t: T) -> impl Iterator<Item = T> + Clone {
    loop_forever::<It<T>>()
}

pub struct It<T>(T);
impl<T> Iterator for It<T> {
    type Item = T;
    fn next(&mut self) -> Option<T> {
        loop_forever()
    }
}
impl<T> Clone for It<T> {}
//~ fn_sig ret_impl: fn(T) -> impl Iterator<Item = T> + Clone
//~ generics ret_impl::{opaque#0}: parent=ret_impl has_self=false []
//~ explicit_item_bounds ret_impl::{opaque#0}: TraitClause(<impl Iterator<Item = T> + Clone as Sized>, polarity:Positive); TraitClause(<impl Iterator<Item = T> + Clone as Iterator>, polarity:Positive); ProjectionClause(Alias { kind: ProjectionTy { def_id: Iterator::Item }, args: [Alias(Alias { kind: Opaque { def_id: ret_impl::{opaque#0} }, args: [T], .. })], .. }, Term::Ty(T)); TraitClause(<impl Iterator<Item = T> + Clone as Clone>, polarity:Positive)
//~ predicates ret_impl::{opaque#0}: TraitClause(<T as Sized>, polarity:Positive); TraitClause(<T as Copy>, polarity:Positive)

pub fn ret_unsized() -> &'static (impl Debug + ?Sized) {
    loop_forever::<&'static u8>()
}
//~ explicit_item_bounds ret_unsized::{opaque#0}: TraitClause(<impl Debug + ?Sized as MetaSized>, polarity:Positive); TraitClause(<impl Debug + ?Sized as Debug>, polarity:Positive)

pub unsafe extern "C" fn c_abi(x: *const u8, y: i32) -> f64 {
    loop_forever()
}
//~ fn_sig c_abi: unsafe extern "C" fn(*const u8, i32) -> f64

pub const fn const_fn() -> bool {
    true
}
//~ fn_sig const_fn: fn() -> bool

pub fn fn_ptrs(f: fn(u8) -> u8, g: unsafe extern "C" fn(), h: for<'a> fn(&'a u8) -> &'a u8, i: extern "C" fn(i32, ...)) {}
//~ fn_sig fn_ptrs: fn(fn(u8) -> u8, unsafe extern "C" fn(), fn(&u8) -> &u8, extern "C" fn(i32, ...))

pub fn never() -> ! {
    loop_forever()
}
//~ fn_sig never: fn() -> !

pub trait Dynable {
    type A;
}

pub fn dyn_arg(x: &dyn Dynable<A = u8>, y: &(dyn Fn(u8) -> u16 + Send)) {}
//~ fn_sig dyn_arg: fn(&dyn Dynable<A = u8>, &dyn Fn(u8) -> u16 + Send)

unsafe extern "C" {
    pub fn ext(x: i32, ...) -> i32;
    pub static EXT: u8;
    pub static mut EXT_MUT: *const u8;
    pub type Opaque;
}
//~ fn_sig {extern#0}::ext: unsafe extern "C" fn(i32, ...) -> i32
//~ type_of {extern#0}::EXT: u8
//~ type_of {extern#0}::EXT_MUT: *const u8
//~ type_of {extern#0}::ext: unsafe extern "C" fn(i32, ...) -> i32 {ext}

pub fn uses_opaque(x: &Opaque) {}
//~ fn_sig uses_opaque: fn(&Opaque)

pub static STATIC: (u8, bool) = (1, true);
//~ type_of STATIC: (u8, bool)

pub const CONST: [u8; 3] = [1, 2, 3];
//~ type_of CONST: [u8; 3]

pub fn closures<T: Copy>(t: T) -> u8 {
    let c = |x: u8| x;
    let k = const { 3 };
    0
}
//~ generics closures::{closure#0}: parent=closures has_self=false [, , ]
//~ generics closures::{constant#0}: parent=closures has_self=false [<const_ty>]
//~ type_of closures::{constant#0}: <const_ty>

#[rustc_dump_clauses]
pub fn where_only<T>(t: T)
where
    T: Iterator,
    T::Item: Copy,
    Option<T>: Clone,
{
}

pub struct Arr<const N: usize, const B: bool>;
pub struct UsesArr {
    pub a: Arr<3, true>,
}
//~ type_of UsesArr::a::{constant#0}: usize
//~ type_of UsesArr::a::{constant#1}: bool
//~ type_of UsesArr::a: Arr<3, true>

pub fn call_arr() {
    let x = make_arr::<{ 2 }>();
}
pub fn make_arr<const M: u8>() -> u8 {
    M
}
//~ type_of call_arr::{constant#0}: u8

unsafe extern "llvm-intrinsic" {
    #[link_name = "llvm.x86.sse2.pause"]
    pub fn pause();
}
//~ fn_sig {extern#1}::pause: unsafe extern "llvm-intrinsic" fn()
