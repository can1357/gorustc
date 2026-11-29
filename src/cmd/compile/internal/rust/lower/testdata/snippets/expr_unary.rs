fn f(mut x: i32, b: bool, r: &i32) -> i32 {
    let a = -x;
    let c = !b;
    let d = *r;
    let e = -(-x);
    let g = &mut x;
    let h = &&x;
    let i = &raw const x;
    let j = &raw mut x;
    let k = !!b;
    let l = - -1;
    a + d + e
}
