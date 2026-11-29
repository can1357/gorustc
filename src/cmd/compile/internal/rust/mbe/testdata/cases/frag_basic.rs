// edition:2021
#![feature(trace_macros, macro_guard_matcher)]
trace_macros!(true);

macro_rules! f_ident { ($i:ident) => { fn $i() {} }; }
f_ident!(alpha);
f_ident!(r#type);
f_ident!(_under);

macro_rules! f_tt { ($t:tt) => { const _: () = $t; }; }
f_tt!(());
f_tt!({ let a = 1; });
f_tt!([1, 2,3]);

macro_rules! f_expr { ($e:expr) => { fn g() -> i32 { $e * 2 } }; }
f_expr!(1 + 2);
f_expr!(if a { b } else { c });
f_expr!(x.foo::<u8>(y)?.await);
f_expr!(-5);
f_expr!("lit");
f_expr!(|a, b| a + b);
f_expr!(match x { _ => 1 });
f_expr!(S { a: 1, ..Default::default() });

macro_rules! f_ty { ($t:ty) => { type Alias = Vec<$t>; }; }
f_ty!(u8);
f_ty!(&'a mut [T; 3]);
f_ty!(fn(i32) -> Option<String>);
f_ty!(dyn Fn() + Send + 'static);
f_ty!(<T as Iterator>::Item);
f_ty!((A, B,));
f_ty!(impl Iterator<Item = u8>);

macro_rules! f_pat { ($p:pat) => { fn h() { let $p = v; } }; }
f_pat!(x);
f_pat!(Some(mut y));
f_pat!((a, b, ..));
f_pat!(Foo { x, y: 1 });
f_pat!((A | B));
macro_rules! f_pat_or { ($p:pat) => { fn ho() { match v { $p => () } } }; }
f_pat_or!(A | B | C(_));
f_pat!(1..=5);
f_pat!(&[first, .., last]);
f_pat!(name @ Some(_));

macro_rules! f_pat_param { ($p:pat_param | $q:pat_param) => { fn k() { match v { $p => 1, $q => 2 } } }; }
f_pat_param!(Some(_) | None);
f_pat_param!(0 | _);

macro_rules! f_path { ($p:path) => { use $p as P; }; }
f_path!(std::collections::HashMap);
f_path!(::core::mem);
f_path!(crate::a::b);
macro_rules! f_path_ty { ($p:path) => { type T = $p; }; }
f_path_ty!(a::b::<u8>::C<T>);
f_path!(self::x);

macro_rules! f_block { ($b:block) => { fn bl() $b }; }
f_block!({});
f_block!({ let a = 1; a + 2 });
f_block!({ unsafe { f() } });

macro_rules! f_stmt { ($s:stmt) => { fn st() { $s; } }; }
f_stmt!(let x = 1);
f_stmt!(x += 1);
f_stmt!(fn inner() {});
f_stmt!(struct S;);

macro_rules! f_item { ($i:item) => { mod m { $i } }; }
f_item!(fn a() {});
f_item!(pub struct S { x: u8 });
f_item!(#[derive(Debug)] enum E { A, B(u8) });
f_item!(impl<T> Trait for Vec<T> where T: Clone {});
f_item!(use a::{b, c::*};);

macro_rules! f_meta { ($m:meta) => { #[$m] fn mt() {} }; }
f_meta!(inline);
f_meta!(cfg(all(unix, not(test))));
f_meta!(doc = "hello");
f_meta!(path::to::attr(a, b = 1));

macro_rules! f_vis { ($v:vis struct $n:ident) => { $v struct $n; }; }
f_vis!(pub struct A1);
f_vis!(pub(crate) struct A2);
f_vis!(struct A3);
f_vis!(pub(in crate::m) struct A4);

macro_rules! f_literal { ($l:literal) => { const L: X = $l; }; }
f_literal!(1);
f_literal!(-2.5e3);
f_literal!("s\n");
f_literal!(b'x');
f_literal!(true);
f_literal!(r#"raw"#);
f_literal!(1u64);

macro_rules! f_lifetime { ($l:lifetime) => { struct R<$l>(&$l u8); }; }
f_lifetime!('a);
f_lifetime!('static);
f_lifetime!('_);

macro_rules! f_guard { ($p:pat $(if $g:guard)?) => { fn gu() { match v { $p $(if $g)? => (), _ => () } } }; }
f_guard!(Some(x));

macro_rules! f_mixed {
    ($name:ident : $t:ty = $e:expr ; $($rest:tt)*) => { static $name: $t = $e; $($rest)* };
}
f_mixed!(ABC: u32 = 4 * 5; fn after() {});
f_mixed!(DEF: &str = "x";);

macro_rules! f_spacing { ($($t:tt)*) => { const S: &str = stringify!($($t)*); }; }
f_spacing!(a+b c.d e::f g<h>i j-=k l=>m);
f_spacing!(#[attr] $x x! y!z [a]b);
f_spacing!(a , b ; c :: d, &&x, ||y, ..=z);
