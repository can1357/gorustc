// Method calls on receivers whose type is an associated type projection
// of a concrete impl (`Self::D` in impl method signatures), with
// associated type bounds referring back to each other (compiler-builtins'
// HInt/DInt).
pub trait MinInt: Copy {
    fn mul2(self, o: Self) -> Self;
}

impl MinInt for u64 {
    fn mul2(self, o: u64) -> u64 {
        self * o
    }
}

impl MinInt for u32 {
    fn mul2(self, o: u32) -> u32 {
        self * o
    }
}

pub trait DInt: MinInt + Add<Output = Self> {
    type H: HInt<D = Self>;
    fn lo(self) -> Self::H;
}

pub trait HInt: MinInt {
    type D: DInt<H = Self> + MinInt;
    fn widen(self) -> Self::D;
    fn widen_mul(self, rhs: Self) -> Self::D;
}

impl DInt for u64 {
    type H = u32;
    fn lo(self) -> u32 {
        self as u32
    }
}

impl HInt for u32 {
    type D = u64;
    fn widen(self) -> Self::D {
        self as u64
    }
    fn widen_mul(self, rhs: Self) -> Self::D {
        self.widen().mul2(rhs.widen())
    }
}
