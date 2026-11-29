struct P { x: i32, y: i32, z: i32 }
struct T(i32, i32, i32);
fn f(p: P, t: T, tup: (i32, i32, i32, i32)) -> i32 {
    let P { x, y: yy, .. } = p;
    let T(a, ..) = t;
    let (first, .., last) = tup;
    let (.., l2) = tup;
    let (f2, ..) = tup;
    let (q, w, e, r) = tup;
    let T(.., c) = T(1, 2, 3);
    let T(_, mid, _) = T(1, 2, 3);
    let P { x: px, y: py, z: pz } = P { x: 1, y: 2, z: 3 };
    let (single,) = (1,);
    x + yy + a + first + last
}
