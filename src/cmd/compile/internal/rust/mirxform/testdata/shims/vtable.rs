pub fn main(s: String) -> usize { let b: Box<dyn FnOnce(u8) -> usize> = Box::new(move |x: u8| s.len() + x as usize); b(1) }
