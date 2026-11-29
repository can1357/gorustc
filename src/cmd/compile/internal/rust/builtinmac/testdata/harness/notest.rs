// edition:2018
pub fn f() {}
#[test]
fn removed() {}
mod m {
    #[test]
    fn also_removed() {}
    pub fn kept() {}
}
