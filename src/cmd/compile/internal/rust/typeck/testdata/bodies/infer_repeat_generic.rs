// Repeat counts naming constants inside generic bodies are evaluated with
// the anon const's identity args (rustc RepeatExprCount anon consts).
pub const N: usize = 3;

pub fn rep<T: Copy>(x: T) -> [T; 3] {
    [x; N]
}

pub struct Grid<T> {
    cells: [T; N],
}

impl<T: Copy> Grid<T> {
    pub fn filled(v: T) -> Grid<T> {
        Grid { cells: [v; N] }
    }
}
