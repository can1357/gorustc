pub fn add(a: i32, b: i32) -> i32 { a + b }

pub mod outer {
    pub fn double(x: i32) -> i32 { x * 2 }
    #[cfg(test)]
    mod tests {
        use super::*;
        #[test]
        fn doubles() { assert_eq!(double(4), 8); }
        mod deeper {
            #[test]
            fn deep() {}
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn adds() { assert_eq!(add(2, 3), 5); }
    #[test]
    #[should_panic]
    fn panics_any() { panic!("x"); }
    #[test]
    #[should_panic(expected = "boom")]
    fn panics() { panic!("boom"); }
    #[test]
    #[ignore]
    fn ignored() { assert!(false); }
    #[test]
    #[ignore = "slow"]
    fn ignored_reason() {}
    #[test]
    fn returns_result() -> Result<(), String> { Ok(()) }
}
