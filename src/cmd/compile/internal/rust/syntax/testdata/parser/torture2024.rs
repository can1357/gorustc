#![feature(never_patterns, guard_patterns, yeet_expr, try_blocks, coroutines, gen_blocks)]
#![allow(unused)]
//! Inner doc.

/// Outer doc.
#[derive(Debug)]
pub(crate) struct S<'a, T: ?Sized + 'a, const N: usize = 3>
where
    T: Clone,
{
    pub a: &'a T,
    b: [u8; N],
}

struct Tup(pub u8, pub(in crate::m) i32);
union U { a: u32, b: f32 }
enum E { A, B(u8), C { x: i32 } = 3, }
mod m {}
extern "C" { fn f(x: i32, ...) -> i32; static mut X: u8; safe fn g(); }
unsafe extern "C" { pub safe static Y: u8; pub unsafe fn h(); }
type A<T> where T: Copy = Vec<T>;
trait Tr<T>: Sized where T: Default { type Assoc<'a>: Copy where Self: 'a; const C: u8 = 1; fn m(&self, x: u8) -> u8 { x } fn n(self: Box<Self>); }
trait Alias = Clone + Send;
impl<T> !Send for S<'_, T> {}
unsafe impl<T: Sync> Sync for Tup {}
impl<'a, T: Clone> S<'a, T> { pub const fn new(a: &'a T) -> Self { loop {} } }
auto trait Auto {}
const _: () = ();
static Z: [u8; 2] = [0; 2];
macro_rules! mac { ($e:expr) => { $e }; }
macro m($x:ident) { $x }
mac!(1);
mac! { 2 }

fn exprs() {
    let a = 1 + 2 * 3 - 4 / 5 % 6;
    let b = a << 1 >> 2 & 3 ^ 4 | 5;
    let c = a == b && b != a || a < b && a >= b;
    let d = -a as i64 as u8;
    let e = &mut &raw const a;
    let f = !*&a;
    let g = (1,);
    let h = [1, 2, 3][0];
    let i = x.0.1;
    let j = x.0 .1;
    let k = a..b;
    let l = ..=b;
    let m = ..;
    let n = a..;
    let o = |x: u8, y| -> u8 { x + y };
    let p = async move || 1;
    let q = move |x| x;
    let r = if a { 1 } else if b { 2 } else { 3 };
    let s = match a { 0 | 1 => 2, x if x > 3 => 4, _ => { 5 } };
    let t = 'l: loop { break 'l 5; };
    let u = 'b: { break 'b 1 };
    let v = unsafe { 1 };
    let w = const { 1 };
    let y = async { 1 }.await;
    let z: Result<u8, ()> = try { 1? };
    let aa = S { a: &1, b: [0; 3] };
    let bb = S { a, ..Default::default() };
    let cc = <Vec<u8> as Default>::default();
    let dd = Vec::<u8>::new();
    let ee = x.method::<u8>(1, 2);
    a += 1; a <<= 2;
    if let Some(x) = y && let Ok(z) = w && a {}
    while let Some(x) = it.next() {}
    for (i, x) in v.iter().enumerate() {}
    return;
    {} - 1;
    match x {} & 2;
    let ff = &pin mut x;
    let gg = gen { yield 1; };
    do yeet 1;
    become f(1);
    let jj = (a as usize) << 2;
    let kk = &&&x;
    let ll = || ();
    let mm = **x.y;
    let nn = -1i32.pow(2);
    let oo = a.0e1;
    super let pp = 1;
    let Some(qq) = x else { return };
}

fn pats() {
    let (a, ref mut b, mut c @ 1..=5, d @ (..)) = t;
    let [first, .., last] = arr;
    let S { a, b: ref c, .. } = s;
    let (E::B(x) | E::C { x, .. }) = e;
    let &(x, y) = r;
    let (1.. | ..=-5 | -3..-1) = n;
    match x { ! }
    match x { Some(y if y > 0) => {}, _ => {} }
    let <T as Tr>::C = c;
    let mut ref r = x;
}

fn tys() {
    let a: fn(u8) -> u8;
    let b: unsafe extern "C" fn(u8, ...);
    let c: for<'a> fn(&'a u8);
    let d: Box<dyn Fn(u8) -> u8 + Send + 'static>;
    let e: impl Iterator<Item = u8> + use<'a, T>;
    let f: *const *mut u8;
    let g: [[u8; 2]; 3];
    let h: !;
    let i: _;
    let j: (u8,);
    let k: &'a mut dyn for<'b> Tr<'b>;
    let l: <T as Iterator>::Item;
    let m: Vec<Vec<u8>>;
    let n: T::Assoc<'a, u8>;
    let o: impl [const] Tr + ?Sized + !Send;
    let p: F<C = 3>;
    let q: unsafe<'a> &'a u8;
}

fn statements() {
    mac!(x);
    mac![x].foo();
    mac! { x }
    #[attr] let x = 1;
    #[attr] foo();
    struct Local;
    fn local() {}
    ;
    let x = 1;; 
}

fn generic<T, U: Into<T>, const C: bool>(t: T) -> impl Fn() where for<'a> &'a T: Send {}
async fn af() {}
const unsafe extern "C" fn cf() {}
reuse to_reuse::foo;

fn prec() {
    a = b = c;
    a += b -= c;
    x = 1..2;
    let r = &a..b;
    let s = -a.b();
    let t = !x?;
    let u = a as u8 as u16;
    let v = |x| x + 1;
    let w = a || b && c || d;
    let y = a & b == c | d ^ e;
    *a = b;
    let z = a..=b + c;
    let q = ..a + b;
    let aa = (a, b).0;
    let bb = f()()[0]?.x;
    let cc = &&x as &u8;
    let dd = return;
    let ee = a - -b * !c;
    let ff = 1 << 2 >> 3;
    let gg = if a { b } else { c } + 1;
    let hh = match a { _ => 1 } * 2;
    let ii = { 1 } & 2;
    let jj = unsafe { x }.y;
    let kk = loop {} + 1;
    let ll = #[a] (1 + 2);
    let mm = || -> u8 { 1 }();
    let nn = move |x: u8| -> u8 { x } (1);
    let oo = a.await?.b.await;
    if a == (S { x: 1 }) {}
    match (S { x: 1 }) { _ => {} }
    for x in 0.. {}
    while x.y < z {}
    let pp = [0u8; N * 2];
    let qq = S::<T> { a: 1 };
    let rr = <S<T>>::f::<U>(x);
    let ss = x.f::<T>().g;
    let tt = x as *const u8 as usize;
    let uu = &mut *x;
    let vv = !!x;
    let ww = (x as u32) < y;
    let xx = (1u8 as u16) << 1;
    'a: while let Some(x) = it.next() { continue 'a; }
    if let A | B = x {}
    let yy = |&(a, b): &(u8, u8)| a;
    let zz = (|| 1)();
}
