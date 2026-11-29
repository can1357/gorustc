// Literals, integer/float inference and simple aggregates.
pub fn literals() {
    let a = 1;
    let b: u8 = 2;
    let c = a + 3;
    let d = 2.5;
    let e: f32 = 1.0;
    let f = true;
    let g = ();
    let h = (1u16, 'x', b);
    let i = [1, 2, 3];
    let j = i[0] + c;
    let k = -d;
    let l = !f;
}

pub const ANSWER: i64 = 40 + 2;

pub static GREETING: &str = "hello";

pub fn returns_i32() -> i32 {
    let x = 7;
    x * 6
}
