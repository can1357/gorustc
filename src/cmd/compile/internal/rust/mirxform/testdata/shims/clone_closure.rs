pub fn main(s: String) -> usize { let x = 5u32; let c = move || s.len() + x as usize; let d = c.clone(); d() }
