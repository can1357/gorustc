// Const blocks, const/static bodies and repeat expressions.
pub const C1: u32 = 1 + 2;
pub const C2: (i8, f32) = (1, 2.0);
pub static S1: [u16; 3] = [1, 2, 3];
pub const N: usize = 4;

pub struct Cp(pub u8);
impl Clone for Cp { fn clone(&self) -> Cp { *self } }
impl Copy for Cp {}

pub fn const_blocks() -> u64 {
    let a = const { 5 };
    let b: u64 = const { 1 + 1 };
    let c = const { N * 2 };
    b
}

pub fn repeats(x: Cp) {
    let a = [0; 8];
    let b = [x; 4];
    let c = [1u8; 3];
    let d: [i16; 3] = [7; 3];
    let e = [Option::None::<u8>; 2];
}
