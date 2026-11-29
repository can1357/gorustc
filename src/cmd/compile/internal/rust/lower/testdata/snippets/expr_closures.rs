fn f() {
    let a = || 1;
    let b = |x| x + 1;
    let c = |x: i32, y: i32| -> i32 { x * y };
    let v = 5;
    let d = move || v;
    let e = |x: i32| move |y: i32| x + y;
    let g = |(a, b): (i32, i32)| a + b;
    let h = |&x: &i32| x;
    let i = |_| ();
}
