#[derive(Clone, Copy, Debug, PartialEq, Eq, Hash, PartialOrd, Ord, Default)]
struct P { x: i32, y: i32 }
#[derive(Debug, Clone)]
enum E { A, B(i32), C { s: String } }
