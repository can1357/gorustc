fn f<'a, 'b: 'a, T: 'a>(x: &'a T, y: &'b u8) -> &'a T where 'b: 'a, T: 'b + Clone { x }
fn g(x: Box<dyn std::fmt::Debug + 'static>) {}
fn hr<F>(f: F) where F: for<'x> Fn(&'x u8) -> &'x u8 {}
