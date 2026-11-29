fn f() -> &'static str { "outer" }
struct S;
fn main() {
    {
        struct S;
        fn f() -> &'static str { "inner" }
        use self::S as Inner;
        let _ = f();
        let _ = Inner;
    }
    let _ = f();
    println!("CHECK_S={}", std::any::type_name::<S>());
}
use self::S as CHECK_S;
