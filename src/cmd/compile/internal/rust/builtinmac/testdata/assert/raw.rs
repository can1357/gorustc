// edition:2018
pub fn r#async(r#async: bool, r#await: i32) {
    assert!(r#async);
    assert!(r#await > 1, r#"raw {} message"#, r#await);
    assert!(r#async || r#await == 2);
}
