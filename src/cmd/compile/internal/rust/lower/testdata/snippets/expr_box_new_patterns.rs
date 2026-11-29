fn f(b: Box<Option<i32>>) -> i32 {
    match *b { Some(x) => x, None => 0 }
}
