// Or-patterns (nested, with bindings in every alternative), `@` bindings
// with subpatterns, let-else, if-let chains and while-let.
pub enum E {
    A(u32),
    B(u32),
    C,
}

pub fn or_bind(e: &E) -> u32 {
    match e {
        E::A(n) | E::B(n) => *n,
        E::C => 0,
    }
}

pub fn nested_or(o: Option<u8>) -> bool {
    matches_small(o)
}

fn matches_small(o: Option<u8>) -> bool {
    match o {
        Some(1 | 2 | 3) => true,
        _ => false,
    }
}

pub fn at_range(x: u32) -> u32 {
    match x {
        n @ 1..=5 => n,
        n @ (6 | 7) => n + 1,
        _ => 0,
    }
}

pub fn at_struct(o: Option<(u8, u8)>) -> u8 {
    match o {
        whole @ Some((a, _)) => {
            let w: Option<(u8, u8)> = whole;
            a
        }
        None => 0,
    }
}

pub fn at_ref(o: &Option<u32>) -> u32 {
    match o {
        s @ Some(_) => {
            let r: &Option<u32> = s;
            1
        }
        None => 0,
    }
}

pub fn let_else(o: Option<u32>) -> u32 {
    let Some(x) = o else {
        return 0;
    };
    x
}

pub fn let_else_ref(o: &Option<(u32, u8)>) -> u8 {
    let Some((_, b)) = o else { return 0 };
    *b
}

pub fn let_chain(a: Option<u32>, b: &Option<u32>) -> u32 {
    if let Some(x) = a
        && let Some(y) = b
        && x > *y
    {
        x - *y
    } else {
        0
    }
}

pub fn while_let(mut o: Option<u32>) -> u32 {
    let mut n = 0;
    while let Some(x) = o {
        n += x;
        o = if x > 0 { Some(x - 1) } else { None };
    }
    n
}
