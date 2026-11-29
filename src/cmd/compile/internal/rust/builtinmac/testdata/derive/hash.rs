
#[derive(Hash)]
struct Unit;

#[derive(Hash)]
pub struct Tuple(i32, pub String);

#[derive(Hash)]
#[allow(dead_code)]
struct Named {
    a: u8,
    pub(crate) b: Vec<u32>,
}

#[derive(Hash)]
struct Generic<'a, T: Copy + 'a, U>
where
    U: Default,
{
    x: &'a T,
    y: U,
}

#[derive(Hash)]
struct Lifetimes<'a, 'b: 'a> {
    a: &'a str,
    b: &'b [u8],
}

#[derive(Hash)]
struct Consts<T, const N: usize = 3> {
    arr: [T; N],
}

#[derive(Hash)]
#[repr(packed)]
struct Packed {
    a: u8,
    b: u32,
}

#[derive(Hash)]
#[repr(C, packed(2))]
struct PackedGeneric<T: Copy> {
    a: T,
    b: u16,
}

#[derive(Hash)]
struct Projections<T: Iterator, U> {
    a: Vec<T>,
    b: <T as Iterator>::Item,
    c: T::Item,
    d: fn(U) -> U,
    e: for<'x> fn(&'x T::Item),
    f: Option<Box<dyn Fn(T) -> U>>,
}

#[derive(Hash)]
struct r#Raw {
    r#type: u8,
    r#fn: (),
}

#[derive(Hash)]
struct Scalars(bool, String, char, &'static u8, *const f64, ());

#[derive(Hash)]
enum Empty {}

#[derive(Hash)]
enum Fieldless {
    A,
    B,
    C,
}

#[derive(Hash)]
enum Single {
    Only(u8),
}

#[derive(Hash)]
enum SingleUnit {
    Alone,
}

#[derive(Hash)]
enum Mixed<T> {
    A,
    B(T, u8),
    C { x: T, y: Box<T> },
    D,
}

#[derive(Hash)]
#[repr(u8)]
enum Discr {
    A = 1,
    B = 5,
    C,
}

#[derive(Hash)]
enum Shapes {
    T(),
    S {},
    U,
}

#[derive(Hash)]
enum Dataful {
    A(u8),
    B,
    C,
    D(u16),
    E { e: u32 },
}

#[derive(Hash)]
enum r#enum {
    r#struct,
    r#match(u8),
}

#[derive(Hash)]
#[repr(packed)]
enum PackedEnum {
    A,
}

fn body() {
    #[derive(Hash)]
    struct Local<T>(T);
    #[derive(Hash)]
    enum LocalEnum {
        X { a: u8 },
        Y,
    }
}
