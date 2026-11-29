fn f<const N: usize>() -> usize { N }
struct A<const N: usize>;
fn g() -> usize {
    const M: usize = 2;
    let a = f::<3>();
    let b = f::<{ 1 + 2 }>();
    let c = f::<M>();
    let d: A<{ M * 2 }> = A;
    let e = [0; { 3 + M }];
    a + b + c
}
