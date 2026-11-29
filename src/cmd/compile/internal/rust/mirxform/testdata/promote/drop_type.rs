pub struct D(pub i32);
impl Drop for D { fn drop(&mut self) {} }
pub fn dropped() -> i32 { let r = &D(1); r.0 }
