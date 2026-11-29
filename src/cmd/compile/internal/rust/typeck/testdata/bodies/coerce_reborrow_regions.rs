// The `&*x` reborrow of a shared reference is skipped only when the target
// region is the source's own region (rustc compares types with regions):
// `'static` literals to `'static` returns/lets/params/fields, parameters
// returned through elided or named lifetimes; everything else reborrows.
pub struct S {
    pub n: u8,
}

pub struct Named {
    pub name: &'static str,
    pub other: &'static u8,
}

impl S {
    pub fn label(&self) -> &'static str {
        "num"
    }
    pub fn label_elided(&self) -> &str {
        "num"
    }
    pub fn me(&self) -> &S {
        self
    }
    pub fn field(&self) -> &u8 {
        &self.n
    }
}

pub fn ident(p: &u8) -> &u8 {
    p
}

pub fn named<'a>(p: &'a u8, _q: &u8) -> &'a u8 {
    p
}

pub fn named_other<'a, 'b: 'a>(_p: &'a u8, q: &'b u8) -> &'a u8 {
    q
}

pub fn branches<'a>(c: bool, p: &'a u8, q: &'a u8) -> &'a u8 {
    if c { p } else { q }
}

pub fn takes(_s: &str) -> usize {
    0
}

pub fn takes_static(_s: &'static str) -> usize {
    0
}

pub fn calls() -> usize {
    takes("lit") + takes_static("lit")
}

pub fn lets(p: &u8) -> u8 {
    let a: &u8 = p;
    let s: &'static str = "x";
    let t: &str = "y";
    let _ = (s, t);
    *a
}

pub fn fields(o: &'static u8) -> Named {
    Named { name: "n", other: o }
}

pub fn tuple(p: &u8) -> (&u8,) {
    (p,)
}

pub const K: &str = "k";

pub fn konst() -> &'static str {
    K
}

pub struct D(pub &'static str, pub &'static u8);

pub enum E {
    V(&'static str),
}

pub fn ctors(o: &'static u8) -> (D, E) {
    (D("moved-left", o), E::V("v"))
}

pub fn array_lub() -> [&'static str; 3] {
    let a = ["x", "y", "z"];
    let b: [&str; 2] = ["p", "q"];
    let _x = &a;
    let _y = &b;
    ["r", "s", "t"]
}

pub fn compound_args(c: bool, n: u8) -> usize {
    let a = takes(if c { "a" } else { "b" });
    let b = takes(match n {
        0 => "zero",
        _ => "many",
    });
    let s: &str = if c { "x" } else { "y" };
    a + b + takes(s)
}

pub struct Conc<'a> {
    records: &'a [u8],
}

impl<'a> Conc<'a> {
    pub fn new(records: &'a [u8]) -> Self {
        Self { records }
    }
    pub fn by_name(records: &'a [u8]) -> Conc<'a> {
        Conc { records }
    }
}

pub trait Value {
    fn label(&self) -> &'static str;
}

pub fn describe(v: &dyn Value) -> (&'static str, u8) {
    (v.label(), 1)
}

pub fn static_call(s: &S) -> &'static str {
    s.label()
}

pub fn deref_block(p: *const S) -> u8 {
    let left = unsafe { &*p };
    left.n
}

pub fn add_one(x: i32) -> i32 {
    x
}

pub static NAMED_OPS: [(&str, fn(i32) -> i32); 2] = [("add_one", add_one), ("again", add_one)];

pub static FIRST: S = S { n: 1 };
pub static SECOND: S = S { n: 2 };
pub static NODES: [&S; 3] = [&FIRST, &SECOND, &FIRST];
