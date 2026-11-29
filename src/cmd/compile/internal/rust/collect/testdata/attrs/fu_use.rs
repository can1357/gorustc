#![allow(unused)]
extern crate fu_lib;
fn main() {
    fu_lib::unmarked(); // probe: unmarked
    fu_lib::m::nested(); // probe: m::nested
}
