
#[derive(Debug)]
struct Unit;

#[derive(Debug)]
pub struct Tuple(i32, pub String);

#[derive(Debug)]
#[allow(dead_code)]
struct Named {
    a: u8,
    pub(crate) b: Vec<u32>,
}

#[derive(Debug)]
struct Generic<'a, T: Copy + 'a, U>
where
    U: Default,
{
    x: &'a T,
    y: U,
}

#[derive(Debug)]
struct Lifetimes<'a, 'b: 'a> {
    a: &'a str,
    b: &'b [u8],
}

#[derive(Debug)]
struct Consts<T, const N: usize = 3> {
    arr: [T; N],
}

#[derive(Debug)]
#[repr(packed)]
struct Packed {
    a: u8,
    b: u32,
}

#[derive(Debug)]
#[repr(C, packed(2))]
struct PackedGeneric<T: Copy> {
    a: T,
    b: u16,
}

#[derive(Debug)]
struct Projections<T: Iterator, U> {
    a: Vec<T>,
    b: <T as Iterator>::Item,
    c: T::Item,
    d: fn(U) -> U,
    e: for<'x> fn(&'x T::Item),
    f: Option<Box<dyn Fn(T) -> U>>,
}

#[derive(Debug)]
struct r#Raw {
    r#type: u8,
    r#fn: (),
}

#[derive(Debug)]
struct Scalars(bool, String, char, &'static u8, *const f64, ());

#[derive(Debug)]
enum Empty {}

#[derive(Debug)]
enum Fieldless {
    A,
    B,
    C,
}

#[derive(Debug)]
enum Single {
    Only(u8),
}

#[derive(Debug)]
enum SingleUnit {
    Alone,
}

#[derive(Debug)]
enum Mixed<T> {
    A,
    B(T, u8),
    C { x: T, y: Box<T> },
    D,
}

#[derive(Debug)]
#[repr(u8)]
enum Discr {
    A = 1,
    B = 5,
    C,
}

#[derive(Debug)]
enum Shapes {
    T(),
    S {},
    U,
}

#[derive(Debug)]
enum Dataful {
    A(u8),
    B,
    C,
    D(u16),
    E { e: u32 },
}

#[derive(Debug)]
enum r#enum {
    r#struct,
    r#match(u8),
}

#[derive(Debug)]
#[repr(packed)]
enum PackedEnum {
    A,
}

fn body() {
    #[derive(Debug)]
    struct Local<T>(T);
    #[derive(Debug)]
    enum LocalEnum {
        X { a: u8 },
        Y,
    }
}

#[derive(Debug)]
struct Many {
    a: u8,
    b: u8,
    c: u8,
    d: u8,
    e: u8,
    f: [u8],
}

#[derive(Debug)]
struct Five(u8, u8, u8, u8, str);

#[derive(Debug)]
struct Six(u8, u8, u8, u8, u8, u8);

#[derive(Debug)]
enum Big {
    Alpha,
    Beta,
    Gamma,
    Delta,
    Epsilon,
}

#[derive(Debug)]
enum BigShapes {
    A(),
    B {},
    C,
    D,
    E,
    F,
}

#[derive(Debug)]
enum ManyFields {
    V { a: u8, b: u8, c: u8, d: u8, e: u8, f: u8 },
    W(u8, u8, u8, u8, u8, u8, u8),
}
