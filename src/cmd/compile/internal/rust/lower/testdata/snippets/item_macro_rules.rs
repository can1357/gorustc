macro_rules! square {
    ($x:expr) => { $x * $x };
}
macro_rules! many {
    () => {};
    ($($t:tt)*) => { $($t)* };
}
fn f() -> i32 { square!(3) }
