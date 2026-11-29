// edition:2021
#![feature(trace_macros, macro_metavar_expr, macro_metavar_expr_concat)]
trace_macros!(true);

macro_rules! mve_count { ($($x:ident),*) => { const N: usize = ${count($x)}; }; }
mve_count!();
mve_count!(a, b, c);

macro_rules! mve_count_depth {
    ($($outer:ident [$($inner:ident)*])*) => {
        const TOTAL: usize = ${count($inner)};
        const OUTER: usize = ${count($inner, 0)};
        const DEEP: usize = ${count($inner, 1)};
        $(const $outer: usize = ${count($inner)};)*
    };
}
mve_count_depth!(A [x y] B [] C [z]);

macro_rules! mve_index_len {
    ($($x:ident)*) => { $(const $x: (usize, usize) = (${index()}, ${len()});)* };
}
mve_index_len!(P Q R);

macro_rules! mve_nested_index {
    ($($a:ident { $($b:ident)* })*) => {
        $($(const $b: [usize; 4] = [${index(1)}, ${len(1)}, ${index()}, ${len(0)}];)*)*
    };
}
mve_nested_index!(o1 { i1 i2 } o2 { i3 });

macro_rules! mve_ignore {
    ($($x:ident),*) => { const UNITS: [(); ${count($x)}] = [$(${ignore($x)} ()),*]; };
}
mve_ignore!(u, v, w);

macro_rules! mve_concat {
    ($name:ident, $lit:literal, $t:tt) => {
        fn ${concat(get_, $name)}() {}
        fn ${concat($name, _, $lit)}() {}
        fn ${concat(prefix, $t, suffix)}() {}
        const ${concat(CONST_, "X")}: u8 = 0;
    };
}
mve_concat!(field, 12, mid);

macro_rules! mve_concat_rep {
    ($($f:ident),*) => { $(fn ${concat(set_, $f)}() {})* };
}
mve_concat_rep!(a, b);

macro_rules! mve_concat_str {
    ($name:ident) => { const NAME: &str = ${concat_str(prefix_, $name, "_suffix")}; };
}
mve_concat_str!(thing);

macro_rules! mve_index_in_expr {
    ($($e:expr),*) => { fn ie() { $(set(${index()}, $e);)* } };
}
mve_index_in_expr!(a + 1, b, c * 2);

macro_rules! mve_count_in_seq {
    ($($group:ident: $($item:expr),*;)*) => { $(const $group: usize = ${count($item)};)* };
}
mve_count_in_seq!(G1: 1, 2; G2: ; G3: 3;);
