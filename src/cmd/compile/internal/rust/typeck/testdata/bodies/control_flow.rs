// Control flow: if/else chains, if-let and let chains, while/while-let,
// labeled loops with break values, for loops over ranges, match with
// guards, bindings, or-patterns and let-else.
pub enum Shape {
    Circle(u32),
    Rect { w: u32, h: u32 },
    Empty,
}

pub fn area(s: &Shape) -> u32 {
    match s {
        Shape::Circle(r) if *r > 10 => 3 * *r * *r,
        Shape::Circle(r) => 3 * *r * *r,
        Shape::Rect { w, h } => *w * *h,
        Shape::Empty => 0,
    }
}

pub fn classify(x: i32) -> u8 {
    if x < 0 {
        0
    } else if x == 0 {
        1
    } else {
        2
    }
}

pub fn loops(limit: u32) -> u32 {
    let mut total = 0;
    for i in 0..limit {
        total += i;
    }
    let mut n = 0u32;
    while n < 3 {
        n += 1;
    }
    let found = 'outer: loop {
        let mut k = 0;
        loop {
            k += 1;
            if k == 5 {
                break 'outer k;
            }
        }
    };
    total + n + found
}

pub fn options(o: Option<u8>, p: Option<u8>) -> u8 {
    if let Some(a) = o && let Some(b) = p {
        return a + b;
    }
    let mut it = 0..3u8;
    let mut sum = 0;
    while let Some(v) = it.next() {
        sum += v;
    }
    let Some(z) = o else { return sum };
    match (o, p) {
        (Some(1) | Some(2), _) | (_, Some(1)) => z,
        _ => 0,
    }
}
