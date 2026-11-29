fn f(x: &mut i32, b: &Box<i32>, pp: &&i32) {
    *x = 1;
    *x += 2;
    let a = **b;
    let c = **pp;
    let d = &*x;
    let e = &mut *x;
}
