// Method probing must not let inference done while computing a later
// autoderef step (normalizing `<Foo<?T> as Deref>::Target` with the only
// impl sets ?T) leak into the candidates of earlier steps (rustc
// methods/method-probe-no-guessing-dyn-trait.rs).
pub trait MyTrait1 {
    fn my_fn(&self) -> u32 {
        1
    }
}
pub struct Foo<T>(pub T);
impl MyTrait1 for Foo<u32> {}
impl Deref for Foo<()> {
    type Target = dyn MyTrait1 + 'static;
    fn deref(&self) -> &(dyn MyTrait1 + 'static) {
        loop {}
    }
}
pub trait MyTrait2 {
    fn my_fn2(&self) -> u32 {
        2
    }
}
impl MyTrait2 for u32 {}
pub struct Bar<T>(pub T, pub u32);
impl Deref for Bar<u8> {
    type Target = dyn MyTrait2 + 'static;
    fn deref(&self) -> &(dyn MyTrait2 + 'static) {
        &self.1
    }
}
pub fn make_foo<T>() -> Foo<T> {
    loop {}
}
pub fn make_bar<T>() -> Bar<T> {
    loop {}
}

pub fn earlier_step_wins() -> u32 {
    let foo = make_foo();
    let r = foo.my_fn();
    let _x: Foo<u32> = foo;
    r
}
pub fn earlier_step_wins_through_ref() -> u32 {
    let foo = make_foo();
    let r = (&foo).my_fn();
    let _x: Foo<u32> = foo;
    r
}
pub fn only_the_dyn_step_applies() -> u32 {
    let bar = make_bar();
    bar.my_fn2()
}
