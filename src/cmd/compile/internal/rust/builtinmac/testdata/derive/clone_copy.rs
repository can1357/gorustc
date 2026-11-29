
#[derive(Clone, Copy)]
struct Unit;

#[derive(Clone, Copy)]
pub struct Tuple(i32, pub String);

#[derive(Clone, Copy)]
#[allow(dead_code)]
struct Named {
    a: u8,
    pub(crate) b: Vec<u32>,
}

#[derive(Clone, Copy)]
struct Generic<'a, T: Copy + 'a, U>
where
    U: Default,
{
    x: &'a T,
    y: U,
}

#[derive(Clone, Copy)]
struct Lifetimes<'a, 'b: 'a> {
    a: &'a str,
    b: &'b [u8],
}

#[derive(Clone, Copy)]
struct Consts<T, const N: usize = 3> {
    arr: [T; N],
}

#[derive(Clone, Copy)]
#[repr(packed)]
struct Packed {
    a: u8,
    b: u32,
}

#[derive(Clone, Copy)]
#[repr(C, packed(2))]
struct PackedGeneric<T: Copy> {
    a: T,
    b: u16,
}

#[derive(Clone, Copy)]
struct Projections<T: Iterator, U> {
    a: Vec<T>,
    b: <T as Iterator>::Item,
    c: T::Item,
    d: fn(U) -> U,
    e: for<'x> fn(&'x T::Item),
    f: Option<Box<dyn Fn(T) -> U>>,
}

#[derive(Clone, Copy)]
struct r#Raw {
    r#type: u8,
    r#fn: (),
}

#[derive(Clone, Copy)]
struct Scalars(bool, String, char, &'static u8, *const f64, ());

#[derive(Clone, Copy)]
enum Empty {}

#[derive(Clone, Copy)]
enum Fieldless {
    A,
    B,
    C,
}

#[derive(Clone, Copy)]
enum Single {
    Only(u8),
}

#[derive(Clone, Copy)]
enum SingleUnit {
    Alone,
}

#[derive(Clone, Copy)]
enum Mixed<T> {
    A,
    B(T, u8),
    C { x: T, y: Box<T> },
    D,
}

#[derive(Clone, Copy)]
#[repr(u8)]
enum Discr {
    A = 1,
    B = 5,
    C,
}

#[derive(Clone, Copy)]
enum Shapes {
    T(),
    S {},
    U,
}

#[derive(Clone, Copy)]
enum Dataful {
    A(u8),
    B,
    C,
    D(u16),
    E { e: u32 },
}

#[derive(Clone, Copy)]
enum r#enum {
    r#struct,
    r#match(u8),
}

#[derive(Clone, Copy)]
#[repr(packed)]
enum PackedEnum {
    A,
}

fn body() {
    #[derive(Clone, Copy)]
    struct Local<T>(T);
    #[derive(Clone, Copy)]
    enum LocalEnum {
        X { a: u8 },
        Y,
    }
}

#[derive(Clone, Copy)]
union Un {
    a: u32,
    b: f32,
}

#[derive(Clone, Copy)]
union GenUn<T: Copy> {
    a: T,
    b: u8,
}
