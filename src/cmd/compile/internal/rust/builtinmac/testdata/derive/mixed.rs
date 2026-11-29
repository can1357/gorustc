
#[derive(PartialEq, Eq, PartialOrd, Ord, Hash, Debug)]
enum Empty {}

#[derive(PartialEq, Eq, PartialOrd, Ord, Hash, Debug)]
enum Fieldless {
    A,
    B,
    C,
}

#[derive(PartialEq, Eq, PartialOrd, Ord, Hash, Debug)]
enum Single {
    Only(u8),
}

#[derive(PartialEq, Eq, PartialOrd, Ord, Hash, Debug)]
enum SingleUnit {
    Alone,
}

#[derive(PartialEq, Eq, PartialOrd, Ord, Hash, Debug)]
enum Mixed<T> {
    A,
    B(T, u8),
    C { x: T, y: Box<T> },
    D,
}

#[derive(PartialEq, Eq, PartialOrd, Ord, Hash, Debug)]
#[repr(u8)]
enum Discr {
    A = 1,
    B = 5,
    C,
}

#[derive(PartialEq, Eq, PartialOrd, Ord, Hash, Debug)]
enum Shapes {
    T(),
    S {},
    U,
}

#[derive(PartialEq, Eq, PartialOrd, Ord, Hash, Debug)]
enum Dataful {
    A(u8),
    B,
    C,
    D(u16),
    E { e: u32 },
}

#[derive(PartialEq, Eq, PartialOrd, Ord, Hash, Debug)]
enum r#enum {
    r#struct,
    r#match(u8),
}

#[derive(PartialEq, Eq, PartialOrd, Ord, Hash, Debug)]
#[repr(packed)]
enum PackedEnum {
    A,
}

fn body() {
    #[derive(PartialEq, Eq, PartialOrd, Ord, Hash, Debug)]
    struct Local<T>(T);
    #[derive(PartialEq, Eq, PartialOrd, Ord, Hash, Debug)]
    enum LocalEnum {
        X { a: u8 },
        Y,
    }
}
