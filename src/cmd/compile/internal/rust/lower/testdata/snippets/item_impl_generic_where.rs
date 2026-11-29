use std::fmt::Display;
struct W<T>(T);
impl<T> std::fmt::Display for W<T> where T: Display + Clone {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result { self.0.fmt(f) }
}
impl<T: Clone> W<T> where T: Default { fn get(&self) -> T { self.0.clone() } }
