struct S;
impl S {
    fn a(self) {}
    fn b(&self) {}
    fn c(&mut self) {}
    fn d(self: Box<Self>) {}
    fn e(mut self) {}
    fn g(self: &Self) {}
    fn h(self: std::rc::Rc<Self>) {}
    fn i() -> Self { S }
    fn j(&self) -> &Self { self }
}
