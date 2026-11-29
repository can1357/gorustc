// Async blocks capturing upvars by move and by reference, async closures.
#![crate_type = "lib"]

pub struct D(pub u32);
impl Drop for D {
    fn drop(&mut self) {}
}

pub async fn noop() {}

pub fn take<F: core::future::Future>(_: F) {}

pub fn by_move(d: D) {
    take(async move {
        noop().await;
        let _x = d.0;
    });
}

pub fn by_ref(d: &D, y: u32) {
    take(async {
        noop().await;
        let _x = d.0 + y;
    });
}

pub fn closure(d: D) {
    let c = async move |x: u32| {
        noop().await;
        d.0 + x
    };
    take(c(1));
}

pub fn closure_ref(d: D) {
    let c = async |x: u32| {
        noop().await;
        d.0 + x
    };
    take(c(1));
    drop(d);
}

pub fn call_once<F: AsyncFnOnce(u32) -> u32>(f: F) {
    take(f(2));
}

pub fn call_ref<F: AsyncFn(u32) -> u32>(f: F) {
    take(f(3));
}

// The ConstructCoroutineInClosureShim shims of an async closure, by move
// (AsyncFnOnce through FnOnce) and by reference (Fn).
pub fn shims(y: u32) {
    let c = async move |x: u32| {
        noop().await;
        x + y
    };
    call_once(c);
    let r = &y;
    let c2 = async move |x: u32| {
        noop().await;
        x + *r
    };
    call_ref(c2);
}

pub fn call_fn<F: Fn(u32) -> Fut, Fut: core::future::Future>(f: F) {
    take(f(4));
}

// The by-reference ConstructCoroutineInClosureShim (`<closure as
// Fn>::call`) of an async closure capturing only a shared reference.
pub fn shim_ref(y: &'static u32) {
    let c = async move |x: u32| x + *y;
    call_fn(c);
}
