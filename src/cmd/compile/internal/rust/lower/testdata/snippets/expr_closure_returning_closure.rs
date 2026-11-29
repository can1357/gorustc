fn make_adder(n: i32) -> impl Fn(i32) -> i32 { move |x| x + n }
fn compose<F, G>(f: F, g: G) -> impl Fn(i32) -> i32 where F: Fn(i32) -> i32, G: Fn(i32) -> i32 {
    move |x| g(f(x))
}
fn h() -> Box<dyn Fn(i32) -> Box<dyn Fn(i32) -> i32>> {
    Box::new(|a| Box::new(move |b| a + b))
}
