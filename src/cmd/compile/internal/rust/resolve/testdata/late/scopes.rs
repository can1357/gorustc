//@ std
//@ edition: 2024
//@ run: ok
#![allow(unused, non_camel_case_types, non_upper_case_globals, unused_labels, irrefutable_let_patterns)]

mod a {
    pub struct Thing;
    pub fn f() -> u8 { 1 }
    pub mod b {
        pub fn g() -> u8 { /*@sup*/super::f() }
        pub fn h() -> u8 { /*@sup2*/super::super::top() }
    }
}
fn top() -> u8 { 0 }

// a type named like a primitive shadows it in type position only
#[allow(non_camel_case_types)]
struct u16;
fn prim(x: /*@p1*/u32, y: /*@p2*/u16) -> /*@p3*/u64 { /*@p4*/u64::from(x) }
fn prim_assoc() -> u32 { /*@p5*/u32::MAX }

enum E { A, B(i32), C { x: i32 } }
type Alias = E;

fn variants(e: E) -> i32 {
    match e {
        /*@v1*/E::A => 0,
        /*@v2*/Alias::B(/*@vb*/n) => /*@vbu*/n,
        /*@v3*/E::C { /*@sh*/x } => /*@shu*/x,
    }
}
fn alias_ctor() -> E { /*@v4*/Alias::B(1) }
fn alias_struct() -> E { /*@v5*/Alias::C { x: 1 } }

fn block_items() -> i32 {
    let /*@bl*/v = 1;
    {
        struct Inner(i32);
        impl Inner { fn get(&self) -> i32 { self.0 } }
        let i = /*@inn*/Inner(2);
        /*@inm*/i.get() + /*@blu*/v
    }
}

fn fn_in_fn() -> i32 {
    let /*@oo*/outer = 3;
    fn inner() -> i32 { let /*@io*/outer = 4; /*@ifn*/outer }
    inner() + /*@ofn*/outer
}

fn if_let(o: Option<i32>) -> i32 {
    if let /*@il*/Some(/*@ilb*/v) = o { /*@ilu*/v } else { 0 }
}

fn let_chain(o: Option<i32>, p: Option<i32>) -> i32 {
    if let Some(/*@lc1*/a) = o && let Some(/*@lc2*/b) = p && /*@lc3*/a > 0 {
        /*@lc4*/a + /*@lc5*/b
    } else { 0 }
}

fn while_let(mut v: Vec<i32>) -> i32 {
    let mut s = 0;
    while let Some(/*@wl*/x) = v.pop() { s += /*@wlu*/x; }
    s
}

fn let_else(o: Option<i32>) -> i32 {
    let Some(/*@le*/v) = o else { return 0 };
    /*@leu*/v
}

fn at_pat(x: i32) -> i32 {
    match x {
        /*@at*/n @ 1..=5 => /*@atu*/n,
        /*@nor*/m @ (6 | 7) => /*@noru*/m,
        _ => 0,
    }
}

fn nested_or(p: (Option<i32>, i32)) -> i32 {
    match p {
        (Some(/*@no1*/k), _) | (None, /*@no2*/k) => /*@no3*/k,
    }
}

fn closures() -> i32 {
    let /*@bb*/base = 10;
    let c = |/*@cp*/q: i32| /*@cpu*/q + /*@cbu*/base;
    let d = move |/*@cp2*/base: i32| /*@cbu2*/base;
    c(1) + d(2)
}

fn shadow_seq() -> i32 {
    let /*@s1*/z = 1;
    let /*@s2*/z = /*@s1u*/z + 1;
    let f = || /*@s2u*/z;
    let /*@s3*/z = 5;
    f() + /*@s3u*/z
}

fn for_loop() -> i32 {
    let mut t = 0;
    /*@fl*/'outer: for /*@fv*/i in 0..3 {
        for j in 0..3 { if j == 1 { /*@fc*/continue 'outer; } t += /*@fvu*/i; }
    }
    t
}

const K: i32 = 7;
fn const_pat(x: i32) -> bool { matches!(x, /*@kp*/K) }
static ST: i32 = 3;
fn static_shadow() -> i32 { /*@stu*/ST }

fn fn_param_shadow() -> i32 { let /*@fps*/top = 2; /*@fpu*/top }

fn struct_shorthand() -> a::Thing { let /*@shx*/x = 1; let _ = E::C { /*@esh*/x }; /*@th*/a::Thing }

fn main() {
    let _ = (a::b::g(), a::b::h(), prim(1, u16), prim_assoc(), variants(E::A), alias_ctor(), alias_struct(),
        block_items(), fn_in_fn(), if_let(None), let_chain(None, None), while_let(vec![]), let_else(None),
        at_pat(1), nested_or((None, 1)), closures(), shadow_seq(), for_loop(), const_pat(1), static_shadow(),
        fn_param_shadow(), struct_shorthand());
    println!("ok");
}

//~ sup: main::a::f
//~ sup2: main::top
//~ p1: prim u32
//~ p2: main::u16
//~ p3: prim u64
//~ p4: prim u64 +1
//~ p5: prim u32 +1
//~ v1: main::E::A::{constructor#0}
//~ v2: main::Alias +1
//~ vb: local@vb
//~ vbu: local@vb
//~ v3: main::E::C
//~ sh: local@sh
//~ shu: local@sh
//~ v4: main::Alias +1
//~ v5: main::Alias +1
//~ inn: main::block_items::Inner::{constructor#0}
//~ inm: traits
//~ blu: local@bl
//~ ifn: local@io
//~ ofn: local@oo
//~ il: core::option::Option::Some::{constructor#0}
//~ ilb: local@ilb
//~ ilu: local@ilb
//~ lc1: local@lc1
//~ lc2: local@lc2
//~ lc3: local@lc1
//~ lc4: local@lc1
//~ lc5: local@lc2
//~ wl: local@wl
//~ wlu: local@wl
//~ le: local@le
//~ leu: local@le
//~ at: local@at
//~ atu: local@at
//~ nor: local@nor
//~ noru: local@nor
//~ no1: local@no1
//~ no2: local@no1
//~ no3: local@no1
//~ cp: local@cp
//~ cpu: local@cp
//~ cbu: local@bb
//~ cp2: local@cp2
//~ cbu2: local@cp2
//~ s1: local@s1
//~ s2: local@s2
//~ s1u: local@s1
//~ s2u: local@s2
//~ s3: local@s3
//~ s3u: local@s3
//~ fv: local@fv
//~ fc: label@fl
//~ fvu: local@fv
//~ kp: main::K
//~ stu: main::ST
//~ fps: local@fps
//~ fpu: local@fps
//~ esh: local@shx
//~ th: main::a::Thing::{constructor#0}
