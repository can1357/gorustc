trait Visitor {
    type Out;
    fn visit<T: Clone>(&mut self, t: &T) -> Self::Out where Self: Sized;
    fn done(self) -> Self::Out where Self: Sized { panic!() }
}
