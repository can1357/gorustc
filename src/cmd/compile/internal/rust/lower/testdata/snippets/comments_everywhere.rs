// before struct
struct S {
    // before field
    a: i32, // after field
    /* block before field */ b: u8,
}
fn f(/* param comment */ x: i32) -> i32 {
    match x {
        // arm comment
        0 => 1, // trailing arm
        _ => 2,
    }
}
// end of file
