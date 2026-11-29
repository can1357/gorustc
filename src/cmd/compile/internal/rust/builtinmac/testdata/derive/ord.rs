
#[derive(Ord)]
struct Unit;

#[derive(Ord)]
pub struct Tuple(i32, pub String);

#[derive(Ord)]
#[allow(dead_code)]
struct Named {
    a: u8,
    pub(crate) b: Vec<u32>,
}

#[derive(Ord)]
struct Generic<'a, T: Copy + 'a, U>
where
    U: Default,
{
    x: &'a T,
    y: U,
}

#[derive(Ord)]
struct Lifetimes<'a, 'b: 'a> {
    a: &'a str,
    b: &'b [u8],
}

#[derive(Ord)]
struct Consts<T, const N: usize = 3> {
    arr: [T; N],
}

#[derive(Ord)]
#[repr(packed)]
struct Packed {
    a: u8,
    b: u32,
}

#[derive(Ord)]
#[repr(C, packed(2))]
struct PackedGeneric<T: Copy> {
    a: T,
    b: u16,
}

#[derive(Ord)]
struct Projections<T: Iterator, U> {
    a: Vec<T>,
    b: <T as Iterator>::Item,
    c: T::Item,
    d: fn(U) -> U,
    e: for<'x> fn(&'x T::Item),
    f: Option<Box<dyn Fn(T) -> U>>,
}

#[derive(Ord)]
struct r#Raw {
    r#type: u8,
    r#fn: (),
}

#[derive(Ord)]
struct Scalars(bool, String, char, &'static u8, *const f64, ());

#[derive(Ord)]
enum Empty {}

#[derive(Ord)]
enum Fieldless {
    A,
    B,
    C,
}

#[derive(Ord)]
enum Single {
    Only(u8),
}

#[derive(Ord)]
enum SingleUnit {
    Alone,
}

#[derive(Ord)]
enum Mixed<T> {
    A,
    B(T, u8),
    C { x: T, y: Box<T> },
    D,
}

#[derive(Ord)]
#[repr(u8)]
enum Discr {
    A = 1,
    B = 5,
    C,
}

#[derive(Ord)]
enum Shapes {
    T(),
    S {},
    U,
}

#[derive(Ord)]
enum Dataful {
    A(u8),
    B,
    C,
    D(u16),
    E { e: u32 },
}

#[derive(Ord)]
enum r#enum {
    r#struct,
    r#match(u8),
}

#[derive(Ord)]
#[repr(packed)]
enum PackedEnum {
    A,
}

fn body() {
    #[derive(Ord)]
    struct Local<T>(T);
    #[derive(Ord)]
    enum LocalEnum {
        X { a: u8 },
        Y,
    }
}

#[derive(Ord)]
enum Interleaved {
    A(u8),
    B,
    C,
    D(u8),
    E,
    F(u8),
}
