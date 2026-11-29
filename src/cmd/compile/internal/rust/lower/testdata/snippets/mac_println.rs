fn f(x: i32, s: &str) {
    println!("hello");
    println!("x = {}", x);
    println!("{} {}", x, s);
    print!("no newline");
    eprintln!("err {x}");
    println!();
}
