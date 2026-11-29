fn outer() -> i32 {
    use std::cmp::max;
    const K: i32 = 2;
    static S: i32 = 3;
    enum Local { A }
    trait LT { fn lt(&self) -> i32 { 1 } }
    impl LT for Local {}
    fn helper(x: i32) -> i32 { max(x, K) }
    helper(S) + Local::A.lt()
}
