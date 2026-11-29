mod t { pub trait Named { const NAME: &'static str; fn name() -> &'static str { Self::NAME } } }
struct S;
impl t::Named for S { const NAME: &'static str = "s"; }
use t::Named as CHECK_N;
fn main() {
    use t::Named;
    let _ = S::name();
}
