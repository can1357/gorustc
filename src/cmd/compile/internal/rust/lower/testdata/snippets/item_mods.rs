mod a {
    pub fn f() {}
    mod b {
        fn g() { super::f(); }
    }
    pub mod c { pub struct S; }
}
mod empty {}
fn h() { a::f(); let _ = a::c::S; }
