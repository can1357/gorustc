// edition:2015
#![feature(trace_macros)]
trace_macros!(true);

macro_rules! ed_pat_or {
    ($p:pat_param | $q:pat) => { fn two_pats() { match v { $p => 1, $q => 2 } } };
    ($($t:tt)*) => { fn pat_or_tts() {} };
}
ed_pat_or!(A | B);
ed_pat_or!(Some(x) | C | D);

macro_rules! ed_pat_greedy {
    ($p:pat) => { fn one_pat() { match v { $p => 1 } } };
    ($($t:tt)*) => { fn pat_tts() {} };
}
ed_pat_greedy!(A | B);
ed_pat_greedy!(Some(x));

macro_rules! ed_pat_param_or { ($p:pat_param | $q:pat_param) => { fn pp() { match v { $p | $q => () } } }; }
ed_pat_param_or!(X | Y);

macro_rules! ed_expr {
    ($e:expr) => { const E: () = { $e; }; };
    ($($t:tt)*) => { const TT: () = (); };
}
ed_expr!(1 + 2);
ed_expr!(const { 5 });
ed_expr!(_);

macro_rules! ed_expr2021 {
    ($e:expr_2021) => { const E2021: () = { $e; }; };
    ($($t:tt)*) => { const TT2021: () = (); };
}
ed_expr2021!(const { 5 });
ed_expr2021!(_);
ed_expr2021!(x.y);

macro_rules! ed_ident {
    ($i:ident) => { const IDENT: &str = stringify!($i); };
    ($t:tt) => { const TT_ONLY: &str = stringify!($t); };
}
ed_ident!(async);
ed_ident!(dyn);
ed_ident!(try);
ed_ident!(gen);
ed_ident!(fn);
ed_ident!(_);

macro_rules! ed_printing { ($($t:tt)*) => { const P: &str = stringify!($($t)* try!(x) async(y) dyn(z) gen(w) await!(q)); }; }
ed_printing!(try!(a) async(b));

macro_rules! ed_dyn_ty { ($t:ty) => { type DT = Box<$t>; }; }
ed_dyn_ty!(dyn Trait);
