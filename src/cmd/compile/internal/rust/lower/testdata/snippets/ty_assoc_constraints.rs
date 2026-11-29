fn f<I: Iterator<Item = u8>>(i: I) {}
fn g<I>(i: I) where I: Iterator<Item: Copy + Default> {}
fn h(i: impl IntoIterator<Item = i32, IntoIter: Clone>) {}
fn k(i: Box<dyn Iterator<Item = (i32, String)>>) {}
