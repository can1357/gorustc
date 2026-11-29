// edition:2021
#![feature(trace_macros, macro_metavar_expr)]
trace_macros!(true);

macro_rules! make_getter {
    ($name:ident, $field:ident) => {
        macro_rules! $name {
            ($$s:expr) => { $$s.$field };
        }
    };
}
make_getter!(get_x, x);
fn use_getter() { let _ = get_x!(point); }

macro_rules! make_repeater {
    ($name:ident) => {
        macro_rules! $name {
            ($$($$e:expr),*) => { [$$($$e * 2),*] };
        }
    };
}
make_repeater!(doubled);
const D: [i32; 3] = doubled!(1, 2, 3);

// The pre-`$$` trick: pass `$` in as a tt.
macro_rules! with_dollar {
    ($d:tt $name:ident) => {
        macro_rules! $name {
            ($d($d x:ident)*) => { $d(fn $d x() {})* };
        }
    };
}
with_dollar!($ fns);
fns!(fa fb);

macro_rules! outer_def {
    () => {
        macro_rules! inner_def {
            ($x:ident) => { struct $x; };
        }
        inner_def!(FromOuter);
    };
}
outer_def!();

macro_rules! unbound_vars {
    ($a:ident) => {
        macro_rules! gen_unbound {
            ($b:ident) => { fn $a() -> $b {} };
        }
    };
}
unbound_vars!(retfn);
gen_unbound!(RetTy);

macro_rules! three_levels {
    ($l1:ident) => {
        macro_rules! level2 {
            ($$l2:ident) => {
                macro_rules! level3 {
                    ($$$$l3:ident) => { fn $l1() {} fn $$l2() {} fn $$$$l3() {} };
                }
            };
        }
    };
}
three_levels!(one);
level2!(two);
level3!(three);

macro_rules! def_with_sep {
    ($name:ident $sep:tt) => {
        macro_rules! $name {
            ($$($$x:expr)$sep*) => { ($$($$x),*) };
        }
    };
}
def_with_sep!(semi_list ;);
const T3: (i32, i32) = semi_list!(1; 2);

macro_rules! dollar_crate_def {
    () => {
        macro_rules! uses_dollar_crate {
            () => { $crate::helper() };
        }
    };
}
dollar_crate_def!();
fn dc() { uses_dollar_crate!(); }

macro_rules! literal_dollar_out { () => { const S: &str = stringify!($$); }; }
literal_dollar_out!();

macro_rules! defines_two {
    ($($n:ident),*) => {
        $(macro_rules! $n { () => { stringify!($n) }; })*
    };
}
defines_two!(da, db);
const DA: &str = da!();
const DB: &str = db!();
