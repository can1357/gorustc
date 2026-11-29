// Front-end coverage: where clauses, `impl Trait` in argument and return
// position, consts and assoc consts in patterns, nested closures, const
// generics, `Self` paths, foreign statics, inline consts, labeled blocks,
// nested items, shadowing and or-pattern bindings.
pub trait Shape {
    const SIDES: u32;
    fn sides(&self) -> u32 {
        Self::SIDES
    }
}

pub struct Tri;
impl Shape for Tri {
    const SIDES: u32 = 3;
}

pub const ZERO: u32 = 0;

unsafe extern "C" {
    static COUNTER: u32;
}

pub fn classify(n: u32) -> u32 {
    match n {
        ZERO => 10,
        Tri::SIDES => 20,
        <Tri as Shape>::SIDES..=7 => 30,
        x @ (8 | 9) => x,
        _ => unsafe { COUNTER },
    }
}

pub fn sum_where<T>(a: T, b: T) -> u32
where
    T: Shape + Copy,
{
    a.sides() + b.sides()
}

pub fn make_adder(k: i32) -> impl Fn(i32) -> i32 {
    move |x| x + k
}

pub fn apply_twice(f: impl Fn(i32) -> i32, x: i32) -> i32 {
    f(f(x))
}

pub fn nested() -> i32 {
    let outer = 2;
    let f = |a: i32| {
        let g = |b: i32| a * b + outer;
        g(a)
    };
    let y = apply_twice(make_adder(1), f(3));
    let y = y + 1;
    let z = 'blk: {
        if y > 100 {
            break 'blk 1;
        }
        y
    };
    let w = const { 4 + 1 };
    z + w
}

pub struct Buf<const N: usize> {
    pub data: [u8; N],
}

impl<const N: usize> Buf<N> {
    pub fn new() -> Self {
        Self { data: [0; N] }
    }
    pub fn len(&self) -> usize {
        N
    }
}

pub fn bufs() -> usize {
    fn local<T: Shape>(t: &T) -> u32 {
        t.sides()
    }
    let b: Buf<4> = Buf::new();
    let c = Buf::<2>::new();
    b.len() + c.len() + local(&Tri) as usize
}

pub enum Op {
    Add(i32, i32),
    Neg(i32),
}

pub fn eval(op: &Op) -> i32 {
    match *op {
        Op::Add(a, b) | Op::Add(b, a) if a > b => a - b,
        Op::Add(a, b) => a + b,
        Op::Neg(v) => -v,
    }
}
