// Opaque return types: `-> impl Trait` bodies (including closures) and
// their use by callers.
pub trait Speak {
    fn speak(&self) -> u8;
}
pub struct Dog;
impl Speak for Dog {
    fn speak(&self) -> u8 {
        1
    }
}

pub fn make_dog() -> impl Speak {
    Dog
}

pub fn use_dog() -> u8 {
    let d = make_dog();
    d.speak()
}

pub fn make_adder(k: i32) -> impl Fn(i32) -> i32 {
    move |x| x + k
}

pub fn use_adder() -> i32 {
    let f = make_adder(3);
    f(4)
}

pub fn make_counter() -> impl FnMut() -> u32 {
    let mut c = 0;
    move || {
        c += 1;
        c
    }
}

pub fn opaque_branches(b: bool) -> impl Speak {
    if b { Dog } else { Dog }
}
