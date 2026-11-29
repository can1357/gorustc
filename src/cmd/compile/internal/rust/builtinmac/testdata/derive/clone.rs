
#[derive(Clone)]
struct Unit;

#[derive(Clone)]
pub struct Tuple(i32, pub String);

#[derive(Clone)]
#[allow(dead_code)]
struct Named {
    a: u8,
    pub(crate) b: Vec<u32>,
}

#[derive(Clone)]
struct Generic<'a, T: Copy + 'a, U>
where
    U: Default,
{
    x: &'a T,
    y: U,
}

#[derive(Clone)]
struct Lifetimes<'a, 'b: 'a> {
    a: &'a str,
    b: &'b [u8],
}

#[derive(Clone)]
struct Consts<T, const N: usize = 3> {
    arr: [T; N],
}

#[derive(Clone)]
#[repr(packed)]
struct Packed {
    a: u8,
    b: u32,
}

#[derive(Clone)]
#[repr(C, packed(2))]
struct PackedGeneric<T: Copy> {
    a: T,
    b: u16,
}

#[derive(Clone)]
struct Projections<T: Iterator, U> {
    a: Vec<T>,
    b: <T as Iterator>::Item,
    c: T::Item,
    d: fn(U) -> U,
    e: for<'x> fn(&'x T::Item),
    f: Option<Box<dyn Fn(T) -> U>>,
}

#[derive(Clone)]
struct r#Raw {
    r#type: u8,
    r#fn: (),
}

#[derive(Clone)]
struct Scalars(bool, String, char, &'static u8, *const f64, ());

#[derive(Clone)]
enum Empty {}

#[derive(Clone)]
enum Fieldless {
    A,
    B,
    C,
}

#[derive(Clone)]
enum Single {
    Only(u8),
}

#[derive(Clone)]
enum SingleUnit {
    Alone,
}

#[derive(Clone)]
enum Mixed<T> {
    A,
    B(T, u8),
    C { x: T, y: Box<T> },
    D,
}

#[derive(Clone)]
#[repr(u8)]
enum Discr {
    A = 1,
    B = 5,
    C,
}

#[derive(Clone)]
enum Shapes {
    T(),
    S {},
    U,
}

#[derive(Clone)]
enum Dataful {
    A(u8),
    B,
    C,
    D(u16),
    E { e: u32 },
}

#[derive(Clone)]
enum r#enum {
    r#struct,
    r#match(u8),
}

#[derive(Clone)]
#[repr(packed)]
enum PackedEnum {
    A,
}

fn body() {
    #[derive(Clone)]
    struct Local<T>(T);
    #[derive(Clone)]
    enum LocalEnum {
        X { a: u8 },
        Y,
    }
}

#[derive(Clone)]
union Un {
    a: u32,
    b: f32,
}

#[derive(Clone)]
union GenUn<T: Copy> {
    a: T,
    b: u8,
}
