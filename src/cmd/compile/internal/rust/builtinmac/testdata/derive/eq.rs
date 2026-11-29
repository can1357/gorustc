
#[derive(Eq)]
struct Unit;

#[derive(Eq)]
pub struct Tuple(i32, pub String);

#[derive(Eq)]
#[allow(dead_code)]
struct Named {
    a: u8,
    pub(crate) b: Vec<u32>,
}

#[derive(Eq)]
struct Generic<'a, T: Copy + 'a, U>
where
    U: Default,
{
    x: &'a T,
    y: U,
}

#[derive(Eq)]
struct Lifetimes<'a, 'b: 'a> {
    a: &'a str,
    b: &'b [u8],
}

#[derive(Eq)]
struct Consts<T, const N: usize = 3> {
    arr: [T; N],
}

#[derive(Eq)]
#[repr(packed)]
struct Packed {
    a: u8,
    b: u32,
}

#[derive(Eq)]
#[repr(C, packed(2))]
struct PackedGeneric<T: Copy> {
    a: T,
    b: u16,
}

#[derive(Eq)]
struct Projections<T: Iterator, U> {
    a: Vec<T>,
    b: <T as Iterator>::Item,
    c: T::Item,
    d: fn(U) -> U,
    e: for<'x> fn(&'x T::Item),
    f: Option<Box<dyn Fn(T) -> U>>,
}

#[derive(Eq)]
struct r#Raw {
    r#type: u8,
    r#fn: (),
}

#[derive(Eq)]
struct Scalars(bool, String, char, &'static u8, *const f64, ());

#[derive(Eq)]
enum Empty {}

#[derive(Eq)]
enum Fieldless {
    A,
    B,
    C,
}

#[derive(Eq)]
enum Single {
    Only(u8),
}

#[derive(Eq)]
enum SingleUnit {
    Alone,
}

#[derive(Eq)]
enum Mixed<T> {
    A,
    B(T, u8),
    C { x: T, y: Box<T> },
    D,
}

#[derive(Eq)]
#[repr(u8)]
enum Discr {
    A = 1,
    B = 5,
    C,
}

#[derive(Eq)]
enum Shapes {
    T(),
    S {},
    U,
}

#[derive(Eq)]
enum Dataful {
    A(u8),
    B,
    C,
    D(u16),
    E { e: u32 },
}

#[derive(Eq)]
enum r#enum {
    r#struct,
    r#match(u8),
}

#[derive(Eq)]
#[repr(packed)]
enum PackedEnum {
    A,
}

fn body() {
    #[derive(Eq)]
    struct Local<T>(T);
    #[derive(Eq)]
    enum LocalEnum {
        X { a: u8 },
        Y,
    }
}

#[derive(Eq)]
union Un {
    a: u32,
    b: f32,
}

#[derive(Eq)]
union GenUn<T: Copy> {
    a: T,
    b: u8,
}
