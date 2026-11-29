#![feature(default_field_values)]

#[derive(Default)]
struct Unit;

#[derive(Default)]
struct EmptyBraces {}

#[derive(Default)]
struct EmptyTuple();

#[derive(Default)]
pub struct Tuple(i32, pub String);

#[derive(Default)]
#[allow(dead_code)]
struct Named {
    a: u8,
    pub(crate) b: Vec<u32>,
}

#[derive(Default)]
struct WithDefaults {
    a: u8 = 7,
    b: Vec<u32>,
    c: (u8, bool) = (1 + 2, true),
}

#[derive(Default)]
struct Generic<'a, T: Copy + 'a, U>
where
    U: Default,
{
    x: Option<&'a T>,
    y: U,
}

#[derive(Default)]
struct Consts<T, const N: usize = 3> {
    arr: [T; N],
}

#[derive(Default)]
#[repr(packed)]
struct Packed {
    a: u8,
    b: u32,
}

#[derive(Default)]
struct Projections<T: Iterator, U> {
    a: Vec<T>,
    b: <T as Iterator>::Item,
    c: T::Item,
    d: Option<fn(U) -> U>,
}

#[derive(Default)]
struct r#Raw {
    r#type: u8,
    r#fn: (),
}

#[derive(Default)]
enum Fieldless {
    A,
    #[default]
    B,
    C,
}

#[derive(Default)]
enum GenericEnum<T> {
    #[default]
    None,
    Some(T),
}

#[derive(Default)]
#[repr(u8)]
enum Discr {
    A = 1,
    #[default]
    B = 5,
    C,
}

#[derive(Default)]
enum StructVariant<T> {
    A(T),
    #[default]
    B { x: u8 = 3, y: Option<u32> = None },
}

#[derive(Default)]
enum r#enum {
    #[default]
    r#struct,
    r#match(u8),
}

fn body() {
    #[derive(Default)]
    struct Local<T>(T);
    #[derive(Default)]
    enum LocalEnum {
        X { a: u8 },
        #[default]
        Y,
    }
}
