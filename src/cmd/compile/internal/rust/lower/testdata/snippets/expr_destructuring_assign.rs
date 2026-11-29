struct S { a: i32, b: i32 }
struct T(i32, i32);
fn f(mut a: i32, mut b: i32, s: S, t: T, arr: [i32; 3]) {
    (a, b) = (b, a);
    [a, b, _] = arr;
    S { a, b } = s;
    T(a, b) = t;
    (a, ..) = (1, 2, 3);
    [a, .., b] = arr;
    _ = a;
    (a, (b, _)) = (1, (2, 3));
}
