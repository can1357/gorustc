// edition:2021
#![feature(trace_macros, decl_macro)]
trace_macros!(true);

macro dm_simple($x:expr) { $x + 1 }
const S1: i32 = dm_simple!(2);

macro dm_multi {
    () => { 0 },
    ($x:expr) => { $x },
    ($x:expr, $($rest:expr),+) => { $x + dm_multi!($($rest),+) },
}
const S2: i32 = dm_multi!();
const S3: i32 = dm_multi!(1, 2, 3);

macro dm_items($($name:ident),*) {
    $(pub fn $name() {})*
}
dm_items!(da, db);

pub macro dm_pub {
    ($t:ty) => { type Pub = $t; }
}
dm_pub!(u8);

macro dm_braces { { $($t:tt)* } => { fn body() { $($t)* } } }
dm_braces!(let a = 1;);

macro dm_trailing_comma {
    (a) => { const A: () = (); },
    (b) => { const B: () = (); },
}
dm_trailing_comma!(b);

macro dm_crate() { $crate::path::to::item }
fn dmc() { let _ = dm_crate!(); }

macro dm_defines_rules($n:ident) {
    macro_rules! $n { () => { struct Defined; }; }
}
dm_defines_rules!(from_decl);
from_decl!();

macro dm_nested_decl($n:ident) {
    macro $n($v:expr) { $v * 2 }
}
dm_nested_decl!(twice);
const S4: i32 = twice!(21);

macro dm_paren_seq($($k:ident = $v:literal);* $(;)?) { $(const $k: i32 = $v;)* }
dm_paren_seq!(K1 = 1; K2 = 2;);

macro_rules! rules_calls_decl { ($e:expr) => { dm_simple!($e) }; }
const S5: i32 = rules_calls_decl!(10);
