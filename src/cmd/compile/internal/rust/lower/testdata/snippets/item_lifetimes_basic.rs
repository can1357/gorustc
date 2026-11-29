struct R<'a> { r: &'a str }
impl<'a> R<'a> { fn get(&self) -> &'a str { self.r } }
fn longest<'a>(x: &'a str, y: &'a str) -> &'a str { if x.len() > y.len() { x } else { y } }
