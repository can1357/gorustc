// Probe: an impl method inherits #[track_caller] from the trait method
// declaration; #[track_caller] closures.
#![feature(closure_track_caller, stmt_expr_attributes)]
use std::panic::Location;

trait Loc {
    #[track_caller]
    fn loc(&self) -> &'static Location<'static>;
}
struct S;
impl Loc for S {
    fn loc(&self) -> &'static Location<'static> { Location::caller() }
}

fn main() {
    let l = S.loc(); let here = line!();
    println!("inherited {}", l.line() == here);
    let c = #[track_caller] || Location::caller().line();
    let v = c(); let here2 = line!();
    println!("closure {}", v == here2);
}
