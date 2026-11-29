// edition:2021
#![feature(trace_macros)]
trace_macros!(true);

macro_rules! count_tts {
    () => { 0usize };
    ($odd:tt $($a:tt $b:tt)*) => { (count_tts!($($a)*) << 1) | 1 };
    ($($a:tt $even:tt)*) => { count_tts!($($a)*) << 1 };
}
const C1: usize = count_tts!(a b c d e f g);

macro_rules! count_rec {
    () => { 0 };
    ($head:tt $($tail:tt)*) => { 1 + count_rec!($($tail)*) };
}
const C2: usize = count_rec!(x y z);

macro_rules! reverse {
    (@acc [$($acc:tt)*]) => { [$($acc),*] };
    (@acc [$($acc:tt)*] $head:tt $($rest:tt)*) => { reverse!(@acc [$head $($acc)*] $($rest)*) };
    ($($t:tt)*) => { reverse!(@acc [] $($t)*) };
}
const R: [i32; 4] = reverse!(1 2 3 4);

macro_rules! parse_kv {
    (@out $($k:ident = $v:expr;)*) => { fn kv() { $(set(stringify!($k), $v);)* } };
    (@in [$($out:tt)*] $k:ident = $v:expr, $($rest:tt)*) => { parse_kv!(@in [$($out)* $k = $v;] $($rest)*); };
    (@in [$($out:tt)*] $k:ident = $v:expr) => { parse_kv!(@out $($out)* $k = $v;); };
    (@in [$($out:tt)*]) => { parse_kv!(@out $($out)*); };
    ($($t:tt)*) => { parse_kv!(@in [] $($t)*); };
}
parse_kv!(a = 1, b = 2 + 3, c = f(x));
parse_kv!();

macro_rules! op_muncher {
    (@e [$($acc:tt)*]) => { $($acc)* };
    (@e [$($acc:tt)*] plus $($r:tt)*) => { op_muncher!(@e [$($acc)* +] $($r)*) };
    (@e [$($acc:tt)*] times $($r:tt)*) => { op_muncher!(@e [$($acc)* *] $($r)*) };
    (@e [$($acc:tt)*] $x:literal $($r:tt)*) => { op_muncher!(@e [$($acc)* $x] $($r)*) };
    ($($t:tt)*) => { op_muncher!(@e [] $($t)*) };
}
const OP: i32 = op_muncher!(1 plus 2 times 3);

macro_rules! fallthrough {
    ($x:ident) => { const IDENT: () = (); };
    ($x:literal) => { const LIT: () = (); };
    ($x:expr) => { const EXPR: () = (); };
    ($($x:tt)*) => { const TTS: () = (); };
}
fallthrough!(foo);
fallthrough!(42);
fallthrough!(1 + 1);
fallthrough!(fn x);

macro_rules! first_rule_wins {
    ($a:tt) => { fn one() {} };
    (x) => { fn two() {} };
}
first_rule_wins!(x);

macro_rules! keyword_rules {
    (struct $n:ident) => { struct $n; };
    (enum $n:ident) => { enum $n {} };
    (fn $n:ident) => { fn $n() {} };
}
keyword_rules!(struct KS);
keyword_rules!(enum KE);
keyword_rules!(fn kf);

macro_rules! impl_ops {
    ($t:ty; $($tr:ident :: $m:ident => $op:tt),* $(,)?) => {
        $(impl $tr for $t { type Output = $t; fn $m(self, o: $t) -> $t { self.0 $op o.0 } })*
    };
}
impl_ops!(W; Add::add => +, Sub::sub => -, Mul::mul => *);

macro_rules! tuple_impls {
    () => {};
    ($first:ident $($rest:ident)*) => {
        impl<$first, $($rest),*> Tup for ($first, $($rest,)*) {}
        tuple_impls!($($rest)*);
    };
}
tuple_impls!(A B C D);

macro_rules! recursive_struct {
    (@field $name:ident { $($done:tt)* } $f:ident : $t:ty, $($rest:tt)*) => {
        recursive_struct!(@field $name { $($done)* pub $f: $t, } $($rest)*);
    };
    (@field $name:ident { $($done:tt)* }) => { pub struct $name { $($done)* } };
    ($name:ident { $($body:tt)* }) => { recursive_struct!(@field $name {} $($body)*); };
}
recursive_struct!(Point { x: f64, y: f64, z: Option<f64>, });

macro_rules! cfg_select_like {
    ({ $($done:tt)* } _ => { $($i:tt)* } $(,)?) => { $($done)* $($i)* };
    ({ $($done:tt)* } $cfg:meta => { $($i:tt)* } $(, $($rest:tt)*)?) => {
        cfg_select_like!({ $($done)* #[cfg($cfg)] mod gated { $($i)* } } $($($rest)*)?);
    };
    ($($t:tt)*) => { cfg_select_like!({} $($t)*); };
}
cfg_select_like! {
    unix => { fn os() -> &'static str { "unix" } },
    windows => { fn os() -> &'static str { "windows" } },
    _ => { fn other() {} }
}

macro_rules! tt_call_style {
    (@call $m:ident $args:tt) => { $m! $args; };
    ($($t:tt)*) => { tt_call_style!(@call inner_target ($($t)*)); };
}
macro_rules! inner_target { ($($t:tt)*) => { fn target() { $($t)* } }; }
tt_call_style!(a(); b(););

macro_rules! depth_braces {
    ({$($inner:tt)*}) => { depth_braces!($($inner)*); };
    ($leaf:ident) => { fn $leaf() {} };
}
depth_braces!({{{{deep}}}});

macro_rules! munch_generics {
    (@gen [$($g:tt)*] > $($rest:tt)*) => { impl<$($g)*> Foo for Bar<$($g)*> { $($rest)* } };
    (@gen [$($g:tt)*] $t:tt $($rest:tt)*) => { munch_generics!(@gen [$($g)* $t] $($rest)*); };
    (< $($rest:tt)*) => { munch_generics!(@gen [] $($rest)*); };
}
munch_generics!(<T, U: Clone> fn f() {});
