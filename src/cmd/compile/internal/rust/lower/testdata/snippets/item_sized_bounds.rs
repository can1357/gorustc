struct B<T: ?Sized> { t: Box<T> }
fn f<T: ?Sized + Send>(t: &T) {}
trait Tr { fn g<U>(u: &U) where U: ?Sized; }
