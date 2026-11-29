// edition:2021
// rustc-flags: --test
#![feature(custom_test_frameworks)]
#![test_runner(crate::my_runner)]
#![reexport_test_harness_main = "test_main"]
pub fn my_runner(tests: &[&i32]) { let _ = tests; }
#[test_case]
static A: i32 = 1;
#[test_case]
const B: i32 = 2;
mod m {
    #[test_case]
    pub static C: i32 = 3;
}
