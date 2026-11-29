struct P { x: (i32, i32), y: [i32; 3] }
fn f(p: &P, t: ((i32, u8), i32), a: [[i32; 2]; 2], i: usize) -> i32 {
    let a1 = p.x.0;
    let a2 = p.y[i];
    let a3 = t.0.1;
    let a4 = a[i][1];
    let a5 = (*p).x.1;
    let a6 = [1, 2, 3][0];
    a1 + a2 + a3 as i32 + a4 + a5 + a6
}
