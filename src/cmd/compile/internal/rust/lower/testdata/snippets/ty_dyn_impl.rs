use std::fmt::Debug;
fn f(a: &dyn Debug, b: Box<dyn Debug + Send>, c: impl Debug, d: &(dyn Debug + Sync)) -> impl Debug + Clone { 1 }
fn g(x: impl Iterator<Item = u8> + Clone) -> impl Iterator<Item = u8> { x }
fn h<T: Debug>(t: T) -> Box<dyn Fn(T) -> String> { panic!() }
