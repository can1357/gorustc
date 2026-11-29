//@ std
//@ run: 1 2 10 20 5 7 9 3 4
#![feature(decl_macro)]
#![allow(unused, unused_labels)]

macro_rules! twice {
    ($e:expr) => {{ let /*@mx*/x = 10; $e + /*@mxu*/x }};
}

macro_rules! mlabel {
    ($body:block) => { /*@ml*/'a: loop { $body; break 'a; } };
}

macro_rules! def_local {
    ($name:ident) => { let $name = 5; };
}

mod defs {
    pub fn helper() -> i32 { 7 }
    pub macro call_helper() { /*@dc*/$crate::defs::helper() }
    pub macro hidden_fn() {{ fn secret() -> i32 { 9 } /*@sec*/secret() }}
}

fn helper() -> i32 { 99 }

macro_rules! outer {
    () => {
        macro_rules! inner { ($v:expr) => { $v + /*@ic*/one() } }
    };
}
fn one() -> i32 { 1 }
outer!();

fn main() {
    let /*@cx*/x = 1;
    let a = twice!(/*@cxu*/x);
    let mut out = vec![];
    /*@ul*/'a: loop {
        mlabel!({ /*@ub*/break 'a; });
    }
    def_local!(/*@yb*/y);
    let b = /*@yu*/y;
    let c = defs::call_helper!();
    let d = defs::hidden_fn!();
    let e = inner!(2);
    out.push(x); out.push(a - x - 10 + 2); out.push(10); out.push(20);
    out.push(b); out.push(c); out.push(d); out.push(e); out.push(4);
    let s: Vec<String> = out.iter().map(|v| v.to_string()).collect();
    println!("{}", s.join(" "));
}

//~ mxu: local@mx
//~ cxu: local@cx
//~ ub: label@ul
//~ yu: local@yb
//~ dc: main::defs::helper
//~ sec: main::main::secret
//~ ic: main::one
