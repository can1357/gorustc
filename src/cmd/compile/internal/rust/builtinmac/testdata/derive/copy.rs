
#[derive(Copy)]
struct Unit;

#[derive(Copy)]
pub struct Tuple(i32, pub String);

#[derive(Copy)]
#[allow(dead_code)]
struct Named {
    a: u8,
    pub(crate) b: Vec<u32>,
}

#[derive(Copy)]
struct Generic<'a, T: Copy + 'a, U>
where
    U: Default,
{
    x: &'a T,
    y: U,
}

#[derive(Copy)]
struct Lifetimes<'a, 'b: 'a> {
    a: &'a str,
    b: &'b [u8],
}

#[derive(Copy)]
struct Consts<T, const N: usize = 3> {
    arr: [T; N],
}

#[derive(Copy)]
#[repr(packed)]
struct Packed {
    a: u8,
    b: u32,
}

#[derive(Copy)]
#[repr(C, packed(2))]
struct PackedGeneric<T: Copy> {
    a: T,
    b: u16,
}

#[derive(Copy)]
struct Projections<T: Iterator, U> {
    a: Vec<T>,
    b: <T as Iterator>::Item,
    c: T::Item,
    d: fn(U) -> U,
    e: for<'x> fn(&'x T::Item),
    f: Option<Box<dyn Fn(T) -> U>>,
}

#[derive(Copy)]
struct r#Raw {
    r#type: u8,
    r#fn: (),
}

#[derive(Copy)]
struct Scalars(bool, String, char, &'static u8, *const f64, ());

#[derive(Copy)]
enum Empty {}

#[derive(Copy)]
enum Fieldless {
    A,
    B,
    C,
}

#[derive(Copy)]
enum Single {
    Only(u8),
}

#[derive(Copy)]
enum SingleUnit {
    Alone,
}

#[derive(Copy)]
enum Mixed<T> {
    A,
    B(T, u8),
    C { x: T, y: Box<T> },
    D,
}

#[derive(Copy)]
#[repr(u8)]
enum Discr {
    A = 1,
    B = 5,
    C,
}

#[derive(Copy)]
enum Shapes {
    T(),
    S {},
    U,
}

#[derive(Copy)]
enum Dataful {
    A(u8),
    B,
    C,
    D(u16),
    E { e: u32 },
}

#[derive(Copy)]
enum r#enum {
    r#struct,
    r#match(u8),
}

#[derive(Copy)]
#[repr(packed)]
enum PackedEnum {
    A,
}

fn body() {
    #[derive(Copy)]
    struct Local<T>(T);
    #[derive(Copy)]
    enum LocalEnum {
        X { a: u8 },
        Y,
    }
}

#[derive(Copy)]
union Un {
    a: u32,
    b: f32,
}

#[derive(Copy)]
union GenUn<T: Copy> {
    a: T,
    b: u8,
}
