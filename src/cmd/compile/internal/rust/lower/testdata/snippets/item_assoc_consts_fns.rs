struct S;
impl S {
    const A: i32 = 1;
    pub const B: &'static str = "b";
    pub fn new() -> Self { S }
    fn assoc() -> i32 { Self::A + S::A }
}
trait T { const X: u8; const Y: u8 = 2; fn x() -> u8 { Self::X + Self::Y } }
impl T for S { const X: u8 = 1; }
