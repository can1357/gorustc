pub fn main(f: &fn(i32) -> i32) -> fn(i32) -> i32 { f.clone() }
