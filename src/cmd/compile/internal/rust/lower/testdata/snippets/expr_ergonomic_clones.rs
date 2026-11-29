#![feature(ergonomic_clones)]
use std::rc::Rc;
fn f(x: Rc<i32>) {
    let a = x.use;
    let c = use || { a };
}
