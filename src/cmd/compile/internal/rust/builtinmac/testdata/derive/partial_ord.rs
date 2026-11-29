
#[derive(PartialOrd)]
struct Unit;

#[derive(PartialOrd)]
pub struct Tuple(i32, pub String);

#[derive(PartialOrd)]
#[allow(dead_code)]
struct Named {
    a: u8,
    pub(crate) b: Vec<u32>,
}

#[derive(PartialOrd)]
struct Generic<'a, T: Copy + 'a, U>
where
    U: Default,
{
    x: &'a T,
    y: U,
}

#[derive(PartialOrd)]
struct Lifetimes<'a, 'b: 'a> {
    a: &'a str,
    b: &'b [u8],
}

#[derive(PartialOrd)]
struct Consts<T, const N: usize = 3> {
    arr: [T; N],
}

#[derive(PartialOrd)]
#[repr(packed)]
struct Packed {
    a: u8,
    b: u32,
}

#[derive(PartialOrd)]
#[repr(C, packed(2))]
struct PackedGeneric<T: Copy> {
    a: T,
    b: u16,
}

#[derive(PartialOrd)]
struct Projections<T: Iterator, U> {
    a: Vec<T>,
    b: <T as Iterator>::Item,
    c: T::Item,
    d: fn(U) -> U,
    e: for<'x> fn(&'x T::Item),
    f: Option<Box<dyn Fn(T) -> U>>,
}

#[derive(PartialOrd)]
struct r#Raw {
    r#type: u8,
    r#fn: (),
}

#[derive(PartialOrd)]
struct Scalars(bool, String, char, &'static u8, *const f64, ());

#[derive(PartialOrd)]
enum Empty {}

#[derive(PartialOrd)]
enum Fieldless {
    A,
    B,
    C,
}

#[derive(PartialOrd)]
enum Single {
    Only(u8),
}

#[derive(PartialOrd)]
enum SingleUnit {
    Alone,
}

#[derive(PartialOrd)]
enum Mixed<T> {
    A,
    B(T, u8),
    C { x: T, y: Box<T> },
    D,
}

#[derive(PartialOrd)]
#[repr(u8)]
enum Discr {
    A = 1,
    B = 5,
    C,
}

#[derive(PartialOrd)]
enum Shapes {
    T(),
    S {},
    U,
}

#[derive(PartialOrd)]
enum Dataful {
    A(u8),
    B,
    C,
    D(u16),
    E { e: u32 },
}

#[derive(PartialOrd)]
enum r#enum {
    r#struct,
    r#match(u8),
}

#[derive(PartialOrd)]
#[repr(packed)]
enum PackedEnum {
    A,
}

fn body() {
    #[derive(PartialOrd)]
    struct Local<T>(T);
    #[derive(PartialOrd)]
    enum LocalEnum {
        X { a: u8 },
        Y,
    }
}

#[derive(PartialOrd)]
enum Interleaved {
    A(u8),
    B,
    C,
    D(u8),
    E,
    F(u8),
}
