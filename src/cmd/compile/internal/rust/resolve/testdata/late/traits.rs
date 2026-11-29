//@ std
//@ run: 3 x=5 9
#![allow(unused)]

mod t {
    pub trait Hello { fn hello(&self) -> i32 { 1 } }
    impl Hello for i32 {}
    pub trait Other { fn other(&self) -> i32 { 2 } }
    impl Other for i32 {}
}

trait Local { fn local(&self) -> i32; }
trait Unused { fn hello(&self) -> i32; }
impl Local for i32 { /*@ilocal*/fn local(&self) -> i32 { 0 } }

fn calls(x: i32) -> i32 {
    use t::Hello;
    let a = /*@m1*/x.hello();
    let b = {
        use t::Other as _;
        /*@m2*/x.other()
    };
    let c = /*@m3*/x.local();
    a + b + c
}

trait Shape { type Area; const SIDES: u8; fn area(&self) -> Self::Area; fn sides() -> u8 { Self::SIDES } }
struct Sq;
impl Shape for Sq {
    /*@ia*/type Area = u32;
    /*@ic*/const SIDES: u8 = 4;
    /*@if*/fn area(&self) -> u32 { 1 }
}

macro_rules! impl_named {
    ($t:ty) => { impl Shape for $t { type Area = u8; const SIDES: u8 = 0; fn area(&self) -> u8 { /*@mac*/0 } } };
}
struct Tri;
impl_named!(Tri);

fn assoc_path() -> u8 { /*@ap*/Sq::SIDES + /*@ap2*/<Tri as Shape>::sides() }

struct Gen<T = u8, U = T>(T, U);
fn gen_default(g: Gen) -> u8 { g.1 }
struct Selfie { next: Option<Box</*@adtself*/Self>> }

fn captured() -> String {
    let /*@fx*/x = 5;
    format!("x={x}")
}

fn closure_label() -> i32 {
    let mut n = 0;
    /*@cl*/'l: loop {
        let f = || { let mut k = 0; /*@inl*/'l: loop { k += 1; /*@cb*/break 'l; } k };
        n += f();
        /*@cb2*/break 'l;
    }
    n
}

async fn asyncs(/*@aa*/a: i32) -> i32 {
    let fut = async { /*@au*/a + 1 };
    fut.await
}

fn main() {
    let x = calls(1) + 0;
    let _ = (assoc_path(), gen_default(Gen(1, 2)), closure_label(), Sq.area(), Tri.area());
    let _ = Selfie { next: None };
    let y = 9;
    println!("{x} {} {y}", captured());
}

//~ m1: traits main::t::Hello, main::Unused
//~ m2: traits main::t::Other
//~ m3: traits main::Local
//~ ilocal: impl main::Local::local
//~ ia: impl main::Shape::Area
//~ ic: impl main::Shape::SIDES
//~ if: impl main::Shape::area
//~ ap: main::Sq +1
//~ ap2: main::Shape::sides
//~ adtself: SelfTyAlias main::Selfie
//~ @"x={x}"+4: local@fx
//~ cb: label@inl
//~ cb2: label@cl
//~ au: local@aa
