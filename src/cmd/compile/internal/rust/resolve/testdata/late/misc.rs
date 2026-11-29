//@ std
//@ run: done
#![feature(decl_macro)]
#![allow(unused, deprecated, unused_labels)]

use std::arch::x86_64::*;

fn legacy() -> i32 {
    unsafe {
        let a = _mm_set1_epi32(1);
        let b = /*@lg*/_mm_shuffle_epi32(a, /*@lga*/0b11);
        _mm_cvtsi128_si32(b)
    }
}

fn prim_mod() -> u8 {
    use std::u8;
    /*@pm*/u8::max_value()
}

fn roots() -> usize {
    /*@er*/::std::mem::size_of::<u8>() + /*@er2*/std::mem::size_of::<u16>() + /*@cr*/crate::one()
}
fn one() -> usize { 1 }

struct CDef<const N: usize = 3>;
fn cdef(_: CDef) {}
const K3: usize = 3;
fn patharg() -> CDef</*@pa*/K3> { CDef::</*@pn*/N3> }
const N3: usize = 3;

fn hrtb<F>(f: F) where F: for<'a> /*@hfn*/Fn(&'a u8) -> /*@hu8*/u8 { }

fn impl_arg(x: impl /*@ia*/Clone + std::fmt::Debug) -> impl /*@ir*/Clone { x }

macro_rules! lbl {
    ($e:expr) => { /*@mlb*/'a: loop { /*@mbr*/break 'a $e; } };
}
fn label_hygiene() -> i32 {
    /*@ulb*/'a: loop {
        let v = lbl!({ /*@ubr*/break 'a 1 });
        break 'a v;
    }
}

macro mk_local($e:expr) { { let /*@dl*/hidden = 2; $e * /*@dlu*/hidden } }
fn def_site() -> i32 { let /*@cb*/hidden = 3; mk_local!(/*@ch*/hidden) }

macro_rules! uses_crate { () => { /*@dc*/$crate::one() } }
fn dollar_crate() -> usize { uses_crate!() }

fn sym_operand() {
    unsafe { std::arch::asm!("/* {} */", sym /*@sym*/one); }
}

fn self_in_trait_default() {}
trait D { fn a() -> u8; fn b() -> u8 { /*@sa*/Self::a() + 1 } }

fn struct_pat(p: std::ops::Range<u8>) -> u8 {
    let std::ops::Range { /*@rs*/start, end: /*@re*/e } = p;
    /*@rsu*/start + /*@reu*/e
}

fn ref_bind(o: &Option<String>) -> usize {
    match o { Some(/*@rb*/ref s) => /*@rbu*/s.len(), None => 0 }
}

fn slice_pat(v: &[u8]) -> u8 {
    match v { [/*@sf*/first, .., /*@sl*/last] => /*@sfu*/first + /*@slu*/last, _ => 0 }
}

fn guard(x: Option<u8>) -> u8 {
    match x { Some(/*@gb*/n) if /*@gbu*/n > 2 => n, _ => 0 }
}

fn main() {
    let _ = (legacy(), prim_mod(), roots(), label_hygiene(), def_site(), dollar_crate());
    let _ = (struct_pat(1..2), ref_bind(&None), slice_pat(&[]), guard(None));
    cdef(CDef);
    println!("done");
}

//~ lg: core::core_arch::x86::sse2::_mm_shuffle_epi32
//~ lga: synth legacy
//~ pm: prim u8 +1
//~ er: core::mem::size_of
//~ er2: core::mem::size_of
//~ cr: main::one
//~ pa: synth patharg
//~ pn: synth patharg
//~ hfn: core::ops::function::Fn
//~ hu8: prim u8
//~ ia: core::clone::Clone
//~ ir: core::clone::Clone
//~ mbr: label@mlb
//~ ubr: label@ulb
//~ dlu: local@dl
//~ ch: local@cb
//~ dc: main::one
//~ sym: main::one
//~ sa: SelfTyParam main::D +1
//~ rs: local@rs
//~ re: local@re
//~ rsu: local@rs
//~ reu: local@re
//~ rb: local@rb
//~ rbu: local@rb
//~ sf: local@sf
//~ sl: local@sl
//~ sfu: local@sf
//~ slu: local@sl
//~ gb: local@gb
//~ gbu: local@gb
