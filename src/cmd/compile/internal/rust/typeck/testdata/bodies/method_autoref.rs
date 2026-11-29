// Method calls with autoref/autoderef: inherent and trait methods.
pub struct Counter {
    pub n: u32,
}

impl Counter {
    pub fn new() -> Counter {
        Counter { n: 0 }
    }
    pub fn get(&self) -> u32 {
        self.n
    }
    pub fn bump(&mut self) {
        self.n += 1;
    }
}

pub trait Describe {
    fn describe(&self) -> u32;
}

impl Describe for Counter {
    fn describe(&self) -> u32 {
        self.get() + 100
    }
}

pub fn use_methods() -> u32 {
    let mut c = Counter::new();
    c.bump();
    let r = &c;
    let x = r.get();
    let y = c.describe();
    let z = 5i32.clone();
    x + y
}
