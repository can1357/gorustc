// Vtable layouts; expected output: vtables.out (`#[rustc_dump_vtable]`
// diagnostics of the real rustc, one block per dumped impl or alias).
#![feature(rustc_attrs)]
#![allow(dead_code, internal_features)]

// 1. single trait, overridden and default methods
trait A1 { fn a(&self); fn b(&self) {} }
struct S1;
#[rustc_dump_vtable]
impl A1 for S1 { fn a(&self) {} }

// 2. chain D -> C -> B -> A
trait A2 { fn a(&self) {} }
trait B2: A2 { fn b(&self) {} }
trait C2: B2 { fn c(&self) {} }
trait D2: C2 { fn d(&self) {} }
struct S2;
impl A2 for S2 {}
impl B2 for S2 {}
impl C2 for S2 {}
#[rustc_dump_vtable]
impl D2 for S2 {}

// 3. diamond D -> B -> A, D -> C -> A
trait A3 { fn a(&self) {} }
trait B3: A3 { fn b(&self) {} }
trait C3: A3 { fn c(&self) {} }
trait D3: B3 + C3 { fn d(&self) {} }
struct S3;
impl A3 for S3 {}
impl B3 for S3 {}
impl C3 for S3 {}
#[rustc_dump_vtable]
impl D3 for S3 {}

// 4. D -> C -> A, C -> B
trait A4 { fn a(&self) {} }
trait B4 { fn b(&self) {} }
trait C4: A4 + B4 { fn c(&self) {} }
trait D4: C4 { fn d(&self) {} }
struct S4;
impl A4 for S4 {}
impl B4 for S4 {}
impl C4 for S4 {}
#[rustc_dump_vtable]
impl D4 for S4 {}

// 5. the complex hierarchy of rustc's vtable.rs comment
trait A5 { fn a(&self) {} }
trait B5 { fn b(&self) {} }
trait C5: A5 + B5 { fn c(&self) {} }
trait D5 { fn d(&self) {} }
trait E5 { fn e(&self) {} }
trait F5: D5 + E5 { fn f(&self) {} }
trait G5: C5 + F5 { fn g(&self) {} }
trait H5 { fn h(&self) {} }
trait I5 { fn i(&self) {} }
trait J5: H5 + I5 { fn j(&self) {} }
trait K5 { fn k(&self) {} }
trait L5 { fn l(&self) {} }
trait M5: K5 + L5 { fn m(&self) {} }
trait N5: J5 + M5 { fn n(&self) {} }
trait O5: G5 + N5 { fn o(&self) {} }
struct S5;
impl A5 for S5 {}
impl B5 for S5 {}
impl C5 for S5 {}
impl D5 for S5 {}
impl E5 for S5 {}
impl F5 for S5 {}
impl G5 for S5 {}
impl H5 for S5 {}
impl I5 for S5 {}
impl J5 for S5 {}
impl K5 for S5 {}
impl L5 for S5 {}
impl M5 for S5 {}
impl N5 for S5 {}
#[rustc_dump_vtable]
impl O5 for S5 {}

// 6. methods excluded from the vtable
trait A6 {
    fn a(&self) {}
    fn sized(&self) where Self: Sized {}
    fn new() -> Self where Self: Sized;
    fn generic<T>(&self, t: T) where Self: Sized {}
    fn z(&self) {}
}
struct S6;
#[rustc_dump_vtable]
impl A6 for S6 { fn new() -> Self { S6 } }

// 7. generic supertraits with two instantiations
trait G7<T> { fn g(&self, t: T) {} }
trait H7: G7<u8> + G7<u16> { fn h(&self) {} }
struct S7;
impl G7<u8> for S7 {}
impl G7<u16> for S7 {}
#[rustc_dump_vtable]
impl H7 for S7 {}

// 8. empty supertraits: no vptr for traits without entries
trait E8 {}
trait F8: E8 { fn f(&self) {} }
trait K8: E8 + F8 { fn k(&self) {} }
struct S8;
impl E8 for S8 {}
impl F8 for S8 {}
#[rustc_dump_vtable]
impl K8 for S8 {}

// 9. a method-less supertrait whose supertrait has methods gets a vptr
trait A9 { fn a(&self) {} }
trait B9: A9 {}
trait C9 { fn c(&self) {} }
trait D9: C9 + B9 { fn d(&self) {} }
struct S9;
impl A9 for S9 {}
impl B9 for S9 {}
impl C9 for S9 {}
#[rustc_dump_vtable]
impl D9 for S9 {}

// 10. impossible where clause: Vacant slot
trait X10<T> { fn f(&self) where T: Copy {} fn g(&self) {} }
struct S10;
#[rustc_dump_vtable]
impl X10<String> for S10 {}

// 11. associated type and Self::Item in signatures
trait It11 { type Item; fn next(&mut self) -> Option<Self::Item>; fn peek(&self) -> u8 { 0 } }
struct S11;
#[rustc_dump_vtable]
impl It11 for S11 { type Item = u8; fn next(&mut self) -> Option<u8> { None } }

// 12. generic trait implemented for a generic type
trait Show12<T> { fn show(&self, t: T) {} fn id(&self) {} }
struct Gen12<T> { t: T }
impl<T> Show12<T> for Gen12<T> {}
#[rustc_dump_vtable]
impl Show12<u8> for u32 {}

// 13. #[track_caller] on the impl method only: reify shim
trait A13 { fn a(&self); fn b(&self); }
struct S13;
#[rustc_dump_vtable]
impl A13 for S13 { #[track_caller] fn a(&self) {} fn b(&self) {} }

// 14. by-value and boxed receivers
trait A14 { fn consume(self); fn boxed(self: Box<Self>) {} fn r(&self) {} }
struct S14;
#[rustc_dump_vtable]
impl A14 for S14 { fn consume(self) {} }

// 15. diamond with generic tops and upcasting slots
trait T15<X> { fn t(&self) {} }
trait L15: T15<u8> { fn l(&self) {} }
trait R15: T15<u8> + T15<i8> { fn r(&self) {} }
trait B15: L15 + R15 { fn b(&self) {} }
struct S15;
impl T15<u8> for S15 {}
impl T15<i8> for S15 {}
impl L15 for S15 {}
impl R15 for S15 {}
#[rustc_dump_vtable]
impl B15 for S15 {}

// 16. trait objects: virtual calls in the vtable of `dyn Trait`
#[rustc_dump_vtable]
type Dyn16 = dyn D3;

// 17. trait object of a generic hierarchy
#[rustc_dump_vtable]
type Dyn17 = dyn H7;

// 18. where Self: Sized supertrait method mix in a 3-level chain
trait A18 { fn a(&self) {} fn s(&self) where Self: Sized {} }
trait B18: A18 { fn b(&self) {} }
trait C18: A18 { fn c(&self) where Self: Sized {} }
trait D18: B18 + C18 { fn d(&self) {} }
struct S18;
impl A18 for S18 {}
impl B18 for S18 {}
impl C18 for S18 {}
#[rustc_dump_vtable]
impl D18 for S18 {}

fn main() {}
