fn f(x: i32, c: char, s: &str, b: bool) -> i32 {
    let a = match x { 0 => 0, -1 => 1, 1..=9 => 2, 10.. => 3, ..=-2 => 4 };
    a + match c { 'a'..='z' => 1, 'A' | 'B' => 2, _ => 3 }
    + match s { "hello" => 1, _ => 0 }
    + match b { true => 1, false => 0 }
}
