// edition:2021
#![feature(trace_macros)]
trace_macros!(true);

macro_rules! r_star { ($($x:ident)*) => { $(fn $x() {})* }; }
r_star!();
r_star!(a);
r_star!(a b c d);

macro_rules! r_plus_sep { ($($x:expr),+) => { const A: [i32; 0] = [$($x,)+]; }; }
r_plus_sep!(1);
r_plus_sep!(1, 2, 3);

macro_rules! r_trailing { ($($x:expr),* $(,)?) => { fn t() { $(f($x);)* } }; }
r_trailing!();
r_trailing!(1);
r_trailing!(1,);
r_trailing!(1, 2, 3,);

macro_rules! r_opt { ($a:ident $(= $b:expr)?) => { let $a $(= $b)?; }; }
fn opt_user() {
    r_opt!(x);
    r_opt!(y = 5);
}

macro_rules! r_nested {
    ($($name:ident { $($field:ident : $ty:ty),* $(,)? })*) => {
        $(struct $name { $($field: $ty),* })*
    };
}
r_nested!(A { x: u8, y: u16 } B {} C { z: Vec<u8>, });

macro_rules! r_nested_sep {
    ($($($x:ident),+);+) => { const N: &[&[&str]] = &[$(&[$(stringify!($x)),+]),+]; };
}
r_nested_sep!(a, b, c; d; e, f);

macro_rules! r_lockstep {
    ($($k:ident => $v:expr),*) => { fn l() { $(map.insert(stringify!($k), $v);)* } };
}
r_lockstep!(one => 1, two => 2, three => 3);

macro_rules! r_mixed_depth {
    ($prefix:ident: $($x:ident)*) => { $(fn $x() { $prefix(); })* };
}
r_mixed_depth!(setup: t1 t2 t3);

macro_rules! r_sep_tokens {
    ($($x:ident)=>*) => { $(const $x: u8 = 0;)* };
}
r_sep_tokens!(P => Q => R);

macro_rules! r_sep_semi { ($($s:stmt);*) => { fn ss() { $($s;)* } }; }
r_sep_semi!(let a = 1; let b = 2; a + b);

macro_rules! r_seq_out_sep { ($($x:ident)*) => { fn so() { f($($x),*); g($($x)-*); h!($($x)+); } }; }
r_seq_out_sep!(a b c);

macro_rules! r_deep {
    ($($a:ident [$($b:ident ($($c:ident)*))*])*) => {
        $(mod $a { $(mod $b { $(fn $c() {})* })* })*
    };
}
r_deep!(m1 [n1 (f1 f2) n2 ()] m2 []);

macro_rules! r_tt_seq { ($($t:tt)*) => { fn tts() { $($t)* } }; }
r_tt_seq!(let x = [1, 2]; if x.len() > 1 { y(); });
r_tt_seq!();

macro_rules! r_zero_or_one_kw { ($(pub)? fn $n:ident) => { fn $n() {} }; }
r_zero_or_one_kw!(pub fn zp);
r_zero_or_one_kw!(fn zq);

macro_rules! r_comma_list { ($first:expr $(, $rest:expr)*) => { fn cl() { f($first); $(g($rest);)* } }; }
r_comma_list!(1);
r_comma_list!(1, 2, 3, 4);

macro_rules! r_attrs {
    ($(#[$m:meta])* $v:vis fn $n:ident) => { $(#[$m])* $v fn $n() {} };
}
r_attrs!(#[inline] #[cfg(test)] pub fn at1);
r_attrs!(fn at2);
r_attrs!(
    /// Docs here
    /// and here
    pub(crate) fn at3
);

macro_rules! r_empty_matcher { () => { fn em() {} }; }
r_empty_matcher!();

macro_rules! r_braces { {$($x:literal)|*} => [ const B: &[i32] = &[$($x),*]; ]; }
r_braces! {1 | 2 | 3}
r_braces![4];

macro_rules! r_repeat_literal_tokens {
    ($($x:ident)*) => { $( impl X for $x {} )* fn after() {} };
}
r_repeat_literal_tokens!(A B);

macro_rules! r_seq_expr_list {
    ($($e:expr);* ; ) => { fn sel() { $( $e; )* } };
}
r_seq_expr_list!(a(); b + c; d.e(); );

macro_rules! r_kleene_question_ident { ($x:ident $(?)?) => { fn $x() {} }; }
r_kleene_question_ident!(kq ?);
r_kleene_question_ident!(kr);

macro_rules! r_generic_params {
    ($name:ident < $($lt:lifetime),* $(,)? $($t:ident),* >) => { struct $name<$($lt,)* $($t),*>($(&$lt (),)* $($t),*); };
}
r_generic_params!(G<'a, 'b, T, U>);
r_generic_params!(H<T>);
