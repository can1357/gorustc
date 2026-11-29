// Traits: associated types and functions, type-relative and qualified
// paths, default methods, generic bounds, trait objects, autoderef.
pub trait Animal {
    type Food;
    fn name(&self) -> u32;
    fn eat(&self, f: Self::Food) -> u32;
    fn make() -> Self
    where
        Self: Sized;
    fn twice(&self) -> u32 {
        self.name() * 2
    }
}

pub struct Dog {
    pub age: u32,
}

impl Animal for Dog {
    type Food = u8;
    fn name(&self) -> u32 {
        self.age
    }
    fn eat(&self, f: u8) -> u32 {
        self.age + f as u32
    }
    fn make() -> Dog {
        Dog { age: 1 }
    }
}

pub fn feed<A: Animal>(a: &A, food: A::Food) -> u32 {
    a.eat(food) + a.twice()
}

pub fn make_two<A: Animal>() -> (A, A) {
    (A::make(), <A as Animal>::make())
}

pub fn dynamic(a: &dyn Animal<Food = u8>) -> u32 {
    a.name()
}

pub fn autoderef(d: &&Dog) -> u32 {
    let x = d.age;
    let y = d.name();
    let z = Dog::make();
    x + y + feed(&z, 3u8) + dynamic(*d)
}
