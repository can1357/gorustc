fn f() {
    let a = k#offset_of(S, a.b.0);
    let b = k#type_ascribe(x, u8);
    let c = k#wrap_binder(x, T);
    let d = k#unwrap_binder(x);
    let k#deref(x) = y;
    let e: k#field_of(S, V.f) = z;
    let f = x.0.1.2;
    let g = x.1e1;
    match x { k#deref(Some(y)) => {} _ => {} }
    let h = &raw mut x;
    let i = #[a] 1 + 2;
    let j = static || 1;
    let k = for<'a> |x: &'a u8| x;
    let l = const || 1;
    let m = x.match { _ => 1 };
    let n = x.yield;
    let o = try bikeshed Foo { 1 };
    let p = async gen { yield 1; };
}
const impl Tr for S {}
const trait CT {}
trait W { fn f(&self) -> impl Sized + use<Self>; }
fn g(x: impl [const] Tr, y: impl ~const Tr) {}
