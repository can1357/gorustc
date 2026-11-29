#![feature(register_tool)]
#![register_tool(mytool)]
#[rustfmt::skip]
#[clippy::cognitive_complexity = "100"]
#[mytool::anything]
struct S;
#[diagnostic::on_unimplemented(message = "nope")]
trait T {}
use self::S as CHECK_S;
fn main() {
    println!("CHECK_S={}", std::any::type_name::<CHECK_S>());
}
