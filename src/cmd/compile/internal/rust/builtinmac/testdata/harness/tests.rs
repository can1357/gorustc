// edition:2021
// rustc-flags: --test
pub fn add(a: u32, b: u32) -> u32 { a + b }

#[test]
fn it_works() { let _ = add(1, 2); }

#[test]
#[should_panic]
fn panics() { loop {} }

#[test]
#[should_panic(expected = "boom")]
fn panics_msg() { loop {} }

#[test]
#[should_panic = "bang"]
fn panics_eq() { loop {} }

#[test]
#[ignore]
fn ignored() {}

#[test]
#[ignore = "slow test"]
fn ignored_msg() {}

#[test]
fn returns_result() -> Result<(), String> { Ok(()) }

mod tests {
    use super::*;
    #[test]
    fn inner_ü() { add(2, 2); }
    mod deeper {
        #[test]
        fn a_deep_one() {}
    }
}

fn helper() {
    #[test]
    fn nested_in_fn() {}
}

fn main() {}
