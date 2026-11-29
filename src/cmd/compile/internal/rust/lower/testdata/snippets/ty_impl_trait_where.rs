fn f<T>(x: impl AsRef<[T]>) -> usize where T: Copy { x.as_ref().len() }
