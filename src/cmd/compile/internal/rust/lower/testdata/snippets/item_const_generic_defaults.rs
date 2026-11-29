struct A<T, const N: usize = 3>([T; N]);
fn f(a: A<u8>, b: A<u8, 4>) {}
impl<T, const N: usize> A<T, N> { const LEN: usize = N; }
