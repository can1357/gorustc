//@ std
//@ run: Macro Root Macro Root
#![feature(decl_macro)]
#[derive(Debug)]
pub enum M { Macro, Root }
macro x($mac:ident, $tr:ident, $m:ident) {
    pub trait $tr {
        fn method(&self) -> M;
        fn $m(&self) -> M;
    }
    pub macro $mac {
        (impl for $t:ty) => {
            impl $tr for $t {
                /*@im*/fn method(&self) -> M { M::Macro }
                /*@ir*/fn $m(&self) -> M { M::Root }
            }
        },
        (check $v:expr) => { println!("{:?} {:?} {:?} {:?}", $v.method(), $v.$m(), $tr::method(&$v), $tr::$m(&$v)); }
    }
}
x!(tt, Tr, method);
struct C;
tt!(impl for C);
fn generic<T: Tr>(t: T) { tt!(check t); }
fn main() { generic(C); }

//~ im: impl main::Tr::method
//~ ir: impl main::Tr::method#1
