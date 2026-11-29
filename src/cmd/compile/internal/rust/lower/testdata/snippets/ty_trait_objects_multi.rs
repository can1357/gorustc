use std::fmt::Debug;
trait A {}
fn f(x: &(dyn A + Send + Sync), y: Box<dyn Debug + Send + Unpin>) {}
