const N: usize = 3;
struct M<const R: usize, const C: usize>([[f64; C]; R]);
fn f(a: [u8; N], b: [u8; N * 2], c: [u8; { N + 1 }], d: [u8; 2 + 2], e: M<2, N>, g: M<{ N - 1 }, 1>) {}
