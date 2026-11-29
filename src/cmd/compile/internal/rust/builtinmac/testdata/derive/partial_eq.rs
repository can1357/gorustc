
#[derive(PartialEq)]
struct Unit;

#[derive(PartialEq)]
pub struct Tuple(i32, pub String);

#[derive(PartialEq)]
#[allow(dead_code)]
struct Named {
    a: u8,
    pub(crate) b: Vec<u32>,
}

#[derive(PartialEq)]
struct Generic<'a, T: Copy + 'a, U>
where
    U: Default,
{
    x: &'a T,
    y: U,
}

#[derive(PartialEq)]
struct Lifetimes<'a, 'b: 'a> {
    a: &'a str,
    b: &'b [u8],
}

#[derive(PartialEq)]
struct Consts<T, const N: usize = 3> {
    arr: [T; N],
}

#[derive(PartialEq)]
#[repr(packed)]
struct Packed {
    a: u8,
    b: u32,
}

#[derive(PartialEq)]
#[repr(C, packed(2))]
struct PackedGeneric<T: Copy> {
    a: T,
    b: u16,
}

#[derive(PartialEq)]
struct Projections<T: Iterator, U> {
    a: Vec<T>,
    b: <T as Iterator>::Item,
    c: T::Item,
    d: fn(U) -> U,
    e: for<'x> fn(&'x T::Item),
    f: Option<Box<dyn Fn(T) -> U>>,
}

#[derive(PartialEq)]
struct r#Raw {
    r#type: u8,
    r#fn: (),
}

#[derive(PartialEq)]
struct Scalars(bool, String, char, &'static u8, *const f64, ());

#[derive(PartialEq)]
enum Empty {}

#[derive(PartialEq)]
enum Fieldless {
    A,
    B,
    C,
}

#[derive(PartialEq)]
enum Single {
    Only(u8),
}

#[derive(PartialEq)]
enum SingleUnit {
    Alone,
}

#[derive(PartialEq)]
enum Mixed<T> {
    A,
    B(T, u8),
    C { x: T, y: Box<T> },
    D,
}

#[derive(PartialEq)]
#[repr(u8)]
enum Discr {
    A = 1,
    B = 5,
    C,
}

#[derive(PartialEq)]
enum Shapes {
    T(),
    S {},
    U,
}

#[derive(PartialEq)]
enum Dataful {
    A(u8),
    B,
    C,
    D(u16),
    E { e: u32 },
}

#[derive(PartialEq)]
enum r#enum {
    r#struct,
    r#match(u8),
}

#[derive(PartialEq)]
#[repr(packed)]
enum PackedEnum {
    A,
}

fn body() {
    #[derive(PartialEq)]
    struct Local<T>(T);
    #[derive(PartialEq)]
    enum LocalEnum {
        X { a: u8 },
        Y,
    }
}
