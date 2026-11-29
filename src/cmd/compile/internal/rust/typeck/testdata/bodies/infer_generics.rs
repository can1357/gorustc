// Generic call inference: from the expected return type, turbofish,
// default type params (not used for inference), Option constructors.
pub struct W<T = i32>(pub T);

fn id<T>(x: T) -> T { x }
fn pair<A, B>(a: A, b: B) -> (A, B) { (a, b) }
fn wrap<T>(x: T) -> W<T> { W(x) }
fn none<T>() -> Option<T> { Option::None }

pub fn from_return_expectation() -> Option<u16> {
    none()
}

pub fn turbofish() {
    let a = id::<u8>(3);
    let b = pair::<i64, _>(1, 2.0);
    let c = none::<bool>();
}

pub fn default_param_not_used() {
    let w = wrap(5);
    let v: W = W(7);
    let u: W<u8> = wrap(1);
}

pub fn let_annotation_drives() {
    let o: Option<i8> = Option::Some(1);
    let p: (u32, f32) = pair(1, 2.0);
    let q = id(id(4u64));
}
