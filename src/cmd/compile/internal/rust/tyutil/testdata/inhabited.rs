// Visible inhabitedness: `match x {}` compiles iff the parameter type is
// visibly uninhabited from the fn's module. Expected: inhabited.out (fns
// the real rustc rejects with E0004, i.e. inhabited types).
#![allow(dead_code, unreachable_code)]
use std::marker::PhantomData;

enum Void {}
struct S1 { v: Void }
struct Gen<T> { t: T }
union U { v: std::mem::ManuallyDrop<Void> }
enum E1 { A(Void), B(Void) }
enum E2 { A(Void), B }
#[non_exhaustive]
enum NE {}
struct Two(u8, Void);
struct Nested { g: Gen<(u8, S1)> }

mod m {
    pub struct Priv { v: super::Void }
    pub struct Pub { pub v: super::Void }
    pub struct Mixed { pub a: u8, b: super::Void }
    pub fn in_priv(x: Priv) -> u8 { match x {} }
    pub fn in_mixed(x: Mixed) -> u8 { match x {} }
    pub mod inner {
        pub fn in_inner(x: super::Priv) -> u8 { match x {} }
    }
}

fn i_void(x: Void) -> u8 { match x {} }
fn i_tuple(x: (u8, Void)) -> u8 { match x {} }
fn i_arr0(x: [Void; 0]) -> u8 { match x {} }
fn i_arr2(x: [Void; 2]) -> u8 { match x {} }
fn i_opt(x: Option<Void>) -> u8 { match x {} }
fn i_res(x: Result<Void, Void>) -> u8 { match x {} }
fn i_res2(x: Result<u8, Void>) -> u8 { match x {} }
fn i_s1(x: S1) -> u8 { match x {} }
fn i_priv(x: m::Priv) -> u8 { match x {} }
fn i_pub(x: m::Pub) -> u8 { match x {} }
fn i_mixed(x: m::Mixed) -> u8 { match x {} }
fn i_ref(x: &Void) -> u8 { match x {} }
fn i_box(x: Box<Void>) -> u8 { match x {} }
fn i_union(x: U) -> u8 { match x {} }
fn i_e1(x: E1) -> u8 { match x {} }
fn i_e2(x: E2) -> u8 { match x {} }
fn i_gen(x: Gen<Void>) -> u8 { match x {} }
fn i_gen_u8(x: Gen<u8>) -> u8 { match x {} }
fn i_phantom(x: PhantomData<Void>) -> u8 { match x {} }
fn i_ne(x: NE) -> u8 { match x {} }
fn i_arr_gen(x: [Gen<Void>; 1]) -> u8 { match x {} }
fn i_two(x: Two) -> u8 { match x {} }
fn i_nested(x: Nested) -> u8 { match x {} }
fn i_unit(x: ()) -> u8 { match x {} }
fn i_tuple3(x: (u8, (u16, E1), u32)) -> u8 { match x {} }
fn i_opt_tuple(x: Option<(u8, Void)>) -> u8 { match x {} }
fn i_fnptr(x: fn(Void)) -> u8 { match x {} }
fn i_raw(x: *const Void) -> u8 { match x {} }
