trait Show { fn show(&self) -> String; }
impl Show for i32 { fn show(&self) -> String { format!("{}", self) } }
impl<T: Show> Show for &T { fn show(&self) -> String { (**self).show() } }
impl<T: Show> Show for [T] { fn show(&self) -> String { String::new() } }
impl<T: Show, const N: usize> Show for [T; N] { fn show(&self) -> String { String::new() } }
