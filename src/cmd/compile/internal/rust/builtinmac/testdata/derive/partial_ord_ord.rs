
#[derive(PartialOrd, Ord)]
struct Unit;

#[derive(PartialOrd, Ord)]
pub struct Tuple(i32, pub String);

#[derive(PartialOrd, Ord)]
#[allow(dead_code)]
struct Named {
    a: u8,
    pub(crate) b: Vec<u32>,
}

#[derive(PartialOrd, Ord)]
struct Generic<'a, T: Copy + 'a, U>
where
    U: Default,
{
    x: &'a T,
    y: U,
}

#[derive(PartialOrd, Ord)]
struct Lifetimes<'a, 'b: 'a> {
    a: &'a str,
    b: &'b [u8],
}

#[derive(PartialOrd, Ord)]
struct Consts<T, const N: usize = 3> {
    arr: [T; N],
}

#[derive(PartialOrd, Ord)]
#[repr(packed)]
struct Packed {
    a: u8,
    b: u32,
}

#[derive(PartialOrd, Ord)]
#[repr(C, packed(2))]
struct PackedGeneric<T: Copy> {
    a: T,
    b: u16,
}

#[derive(PartialOrd, Ord)]
struct Projections<T: Iterator, U> {
    a: Vec<T>,
    b: <T as Iterator>::Item,
    c: T::Item,
    d: fn(U) -> U,
    e: for<'x> fn(&'x T::Item),
    f: Option<Box<dyn Fn(T) -> U>>,
}

#[derive(PartialOrd, Ord)]
struct r#Raw {
    r#type: u8,
    r#fn: (),
}

#[derive(PartialOrd, Ord)]
struct Scalars(bool, String, char, &'static u8, *const f64, ());

#[derive(PartialOrd, Ord)]
enum Empty {}

#[derive(PartialOrd, Ord)]
enum Fieldless {
    A,
    B,
    C,
}

#[derive(PartialOrd, Ord)]
enum Single {
    Only(u8),
}

#[derive(PartialOrd, Ord)]
enum SingleUnit {
    Alone,
}

#[derive(PartialOrd, Ord)]
enum Mixed<T> {
    A,
    B(T, u8),
    C { x: T, y: Box<T> },
    D,
}

#[derive(PartialOrd, Ord)]
#[repr(u8)]
enum Discr {
    A = 1,
    B = 5,
    C,
}

#[derive(PartialOrd, Ord)]
enum Shapes {
    T(),
    S {},
    U,
}

#[derive(PartialOrd, Ord)]
enum Dataful {
    A(u8),
    B,
    C,
    D(u16),
    E { e: u32 },
}

#[derive(PartialOrd, Ord)]
enum r#enum {
    r#struct,
    r#match(u8),
}

#[derive(PartialOrd, Ord)]
#[repr(packed)]
enum PackedEnum {
    A,
}

fn body() {
    #[derive(PartialOrd, Ord)]
    struct Local<T>(T);
    #[derive(PartialOrd, Ord)]
    enum LocalEnum {
        X { a: u8 },
        Y,
    }
}
