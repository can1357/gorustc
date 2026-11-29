use std::cell::Cell;
pub const C: Cell<i32> = Cell::new(1);
pub fn cell() -> i32 { let r = &C; r.get() }
