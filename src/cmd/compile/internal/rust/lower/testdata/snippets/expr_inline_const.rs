fn f() -> usize {
    let a = const { 1 + 2 };
    let b = [const { None::<i32> }; 4];
    a + b.len()
}
