
// Impls: inherent and trait impls, blanket, negative, unsafe, default,
// impls for references, tuples, arrays, slices, dyn and fn pointers.

pub struct S<T>(T);

pub trait Tr<X = Self> {
    type Out;
    const C: u8;
    fn f(&self, x: X) -> Self::Out;
    fn g() {}
}

#[rustc_dump_clauses]
#[rustc_dump_generics]
impl<T: Copy> S<T> {
    #[rustc_dump_clauses]
    #[rustc_dump_generics]
    pub fn new<U>(t: T, u: U) -> Self
    where
        U: Clone,
    {
        loop_forever()
    }
    pub const K: u8 = 3;
}
//~ header {impl#5}: inherent
//~ type_of {impl#5}: S<T>
//~ fn_sig {impl#5}::new: fn(T, U) -> S<T>
//~ type_of {impl#5}::K: u8
//~ assoc {impl#5}: fn new; const K

pub fn loop_forever<T>() -> T {
    loop_forever()
}

#[rustc_dump_clauses]
impl<T: Iterator<Item = U>, U: Debug> Tr<U> for S<T>
where
    T: Clone,
{
    #[rustc_dump_clauses]
    type Out = Option<U>;
    const C: u8 = 1;
    #[rustc_dump_clauses]
    fn f(&self, x: U) -> Option<U> {
        loop_forever()
    }
}
//~ header {impl#6}: positive <S<T> as Tr<U>>
//~ assoc {impl#6}: type Out impls Tr::Out; const C impls Tr::C; fn f (method) impls Tr::f
//~ impl_ids {impl#6}: Tr::Out->{impl#6}::Out; Tr::C->{impl#6}::C; Tr::f->{impl#6}::f
//~ type_of {impl#6}::Out: Option<U>
//~ fn_sig {impl#6}::f: fn(&S<T>, U) -> Option<U>
//~ defaultness {impl#6}::f: final

#[rustc_dump_clauses]
impl<T: ?Sized> Tr for &T {
    type Out = ();
    const C: u8 = 2;
    fn f(&self, x: &T) {}
}
//~ header {impl#7}: positive <&T as Tr>
//~ type_of {impl#7}: &T

#[rustc_dump_clauses]
impl<A: Clone, B> Tr<(B, A)> for (A, B) {
    type Out = [A; 4];
    const C: u8 = 3;
    fn f(&self, x: (B, A)) -> [A; 4] {
        loop_forever()
    }
}
//~ header {impl#8}: positive <(A, B) as Tr<(B, A)>>

#[rustc_dump_clauses]
impl<T, const N: usize> Tr for [T; N] {
    type Out = T;
    const C: u8 = 4;
    fn f(&self, x: [T; N]) -> T {
        loop_forever()
    }
}
//~ header {impl#9}: positive <[T; N] as Tr>

impl Tr<u8> for dyn Debug + Send {
    type Out = u8;
    const C: u8 = 5;
    fn f(&self, x: u8) -> u8 {
        x
    }
}
//~ header {impl#10}: positive <dyn Debug + Send as Tr<u8>>

pub struct NS<T>(T);
impl<T> !Send for NS<T> {}
//~ header {impl#11}: negative <NS<T> as Send>

pub unsafe trait UnsafeTr {}

unsafe impl<T> UnsafeTr for S<T> {}
//~ header {impl#12}: unsafe positive <S<T> as UnsafeTr>

impl Tr for fn(u8) -> u16 {
    type Out = u16;
    const C: u8 = 6;
    fn f(&self, x: fn(u8) -> u16) -> u16 {
        loop_forever()
    }
}
//~ header {impl#13}: positive <fn(u8) -> u16 as Tr>

#[rustc_dump_clauses]
impl<T: Copy> Tr<u8> for [T] {
    default type Out = T;
    const C: u8 = 7;
    default fn f(&self, x: u8) -> Self::Out {
        loop_forever()
    }
}
//~ defaultness {impl#14}::f: default(has_value)
//~ defaultness {impl#14}::Out: default(has_value)
//~ defaultness {impl#14}::C: final
//~ defaultness Tr::f: default
//~ defaultness Tr::g: default(has_value)

#[rustc_dump_clauses]
default impl<T: Clone> Tr for Option<T> {
    type Out = T;
}
//~ header {impl#15}: positive <Option<T> as Tr>

pub struct Ptr<T: ?Sized> {
    pub meta: u8,
    pub p: *const T,
    pub marker: PhantomData<T>,
}

impl<T: ?Sized + Unsize<U>, U: ?Sized> CoerceUnsized<Ptr<U>> for Ptr<T> {}
//~ coerce_unsized {impl#16}: 1
//~ header {impl#16}: positive <Ptr<T> as CoerceUnsized<Ptr<U>>>

pub trait Blanket<X> {}

#[rustc_dump_clauses]
impl<T: Debug, X> Blanket<X> for T where X: Blanket<T> {}
//~ header {impl#17}: positive <T as Blanket<X>>
