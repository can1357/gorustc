// Nested closures (captures propagate through the outer closure) and
// closures passed to generic functions.
pub struct S {
    pub a: i32,
    pub b: Tag,
}

pub struct Tag {
    pub id: u32,
}

pub fn take<T>(_t: T) {}

pub fn call_fn<F: Fn() -> i32>(f: F) -> i32 {
    f()
}

pub fn call_mut<F: FnMut()>(mut f: F) {
    f();
}

pub fn call_once<F: FnOnce()>(f: F) {
    f();
}

pub fn nested_read(s: S) -> i32 {
    let outer = || {
        let inner = || s.a;
        inner()
    };
    outer()
}

pub fn nested_mut(mut n: i32) {
    let mut outer = || {
        let mut inner = || n += 1;
        inner();
    };
    outer();
}

pub fn nested_local_not_captured(k: i32) -> i32 {
    let outer = || {
        let local = 3;
        let inner = || local + k;
        inner()
    };
    outer()
}

pub fn nested_move_inner(s: S) {
    let outer = || {
        let inner = move || take(s.b);
        inner();
    };
    outer();
}

pub fn generic_fn(s: S) -> i32 {
    call_fn(|| s.a)
}

pub fn generic_fnmut(mut s: S) {
    call_mut(|| s.a += 1);
}

pub fn generic_fnonce(s: S) {
    call_once(|| take(s.b));
}

pub fn generic_fnonce_by_ref(s: S) {
    call_once(|| {
        let _r = &s.a;
    });
}
