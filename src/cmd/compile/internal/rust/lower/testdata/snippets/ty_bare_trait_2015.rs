// edition: 2015
trait T {}
fn f(x: &T, y: Box<T + Send>) {}
