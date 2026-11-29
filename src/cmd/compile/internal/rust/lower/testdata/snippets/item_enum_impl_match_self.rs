enum Op { Add, Sub }
impl Op {
    fn apply(&self, a: i32, b: i32) -> i32 {
        match self { Op::Add => a + b, Self::Sub => a - b }
    }
}
