#[track_caller] fn tc(x: u32) -> u32 { x }
pub fn main() -> fn(u32) -> u32 { tc }
