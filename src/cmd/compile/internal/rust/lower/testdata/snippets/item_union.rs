union U { a: u32, b: f32 }
#[repr(C)]
union V<T: Copy> { t: T, raw: [u8; 4] }
