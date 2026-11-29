#![feature(trait_alias)]
trait Num = Copy + Clone + Default;
trait Fns<T> = Fn(T) -> T where T: Copy;
