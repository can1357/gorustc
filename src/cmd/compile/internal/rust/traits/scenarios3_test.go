package traits

import "cmd/compile/internal/rust/ty"

func scenarios3() []scenario {
	plain := ty.CoroutineKind{Tag: ty.PlainCoroutine, Movability: ty.Movable}
	static := ty.CoroutineKind{Tag: ty.PlainCoroutine, Movability: ty.Static}
	return []scenario{
		{name: "well_formedness", decls: `
struct Wrap<T>(T);
struct Bound<T: Copy>(T);
struct NC;
trait Tr { type A; }
impl Tr for u16 { type A = u8; }
trait Future2 {}
fn gs<T>();
fn gu<T: ?Sized>();
`, checks: []ck{
			ev("", "WF(Wrap<u8>)", "Ok", "fn c(_: Wrap<u8>) {}"),
			ev("", "WF(Wrap<[u8]>)", "Err", "fn c(_: &Wrap<[u8]>) {}").bad_(),
			ev("", "WF(&mut Wrap<dyn Future2>)", "Err", "fn c(_: &mut Wrap<dyn Future2>) {}").bad_(),
			ev("", "WF(Bound<u8>)", "Ok", "fn c(_: Bound<u8>) {}"),
			ev("", "WF(Bound<NC>)", "Err", "fn c(_: Bound<NC>) {}").bad_(),
			ev("", "WF([[u8]])", "Err", "fn c(_: &[[u8]]) {}").bad_(),
			ev("", "WF(([u8], u8))", "Err", "fn c(_: &([u8], u8)) {}").bad_(),
			ev("", "WF((u8, [u8]))", "Ok", "fn c(_: &(u8, [u8])) {}"),
			ev("", "WF(<u16 as Tr>::A)", "Ok", "fn c(_: <u16 as Tr>::A) {}"),
			ev("", "WF(<u32 as Tr>::A)", "Err", "fn c(_: <u32 as Tr>::A) {}").bad_(),
			ev("gs", "WF(Wrap<T>)", "Ok", "fn c<T>(_: Wrap<T>) {}"),
			ev("gu", "WF(Wrap<T>)", "Err", "fn c<T: ?Sized>(_: &Wrap<T>) {}").bad_(),
			ev("", "WF(fn(Wrap<[u8]>))", "Err", "fn c(_: fn(&Wrap<[u8]>)) {}").bad_(),
			ev("", "WF(?0)", "Ambig", "fn c() { let x = Default::default(); let _: u8 = x; }"),
			ful("", "stalled(3) ok ?0=u8", "fn c() { let x = Default::default(); let _: Bound<_> = Bound(x); let _: u8 = x; }", "WF(Bound<?0>)", "?0 := u8"),
			ful("", "stalled(1) select ?0=Bound<NC>", "fn c(_: Bound<NC>) {}", "WF(?0)", "?0 := Bound<NC>").bad_(),
		}},
		{name: "crate_views", decls: `
trait Borrow<B: ?Sized> {}
impl<T: ?Sized> Borrow<T> for T {}
fn want<B: ?Sized, T: Borrow<B> + ?Sized>(t: &T) -> &B;
#[crate = "down"] struct BStr([u8]);
#[crate = "down"] impl Borrow<BStr> for [u8] {}
trait Marker {}
#[crate = "down"] impl Marker for u8 {}
`, checks: []ck{
			// Upstream inference picks the only impl it can see...
			ful("", "ok ?0=[u8]", "fn c(x: &[u8]) { let _ = want(x); }", "[u8]: Borrow<?0>").in("local"),
			sel("", "[u8]: Borrow<[u8]>", "impl#0[[u8]]", "fn c(x: &[u8]) { let _: &[u8] = want(x); }").in("local"),
			// ...while the downstream impl makes it ambiguous downstream and
			// in the whole program.
			ful("", "ambiguity ?0=_", "fn c(x: &[u8]) { let _ = want(x); }", "[u8]: Borrow<?0>").in("down").bad_(),
			ful("", "ambiguity ?0=_", "fn c(x: &[u8]) { let _ = want(x); }", "[u8]: Borrow<?0>").bad_(),
			sel("", "[u8]: Borrow<BStr>", "impl#1[]", "fn c(x: &[u8]) { let _: &BStr = want(x); }").in("down"),
			ev("", "u8: Marker", "Err", "fn c() { fn n<T: Marker>() {} n::<u8>(); }").in("local").bad_(),
			ev("", "u8: Marker", "Ok", "fn c() { fn n<T: Marker>() {} n::<u8>(); }").in("down"),
			// Global cache: a failure in the local view is not shared with
			// the whole program, a success there is.
			ev("", "u8: Marker", "Ok", "fn c() { fn n<T: Marker>() {} n::<u8>(); }"),
			ev("", "[u8]: Borrow<[u8]>", "Ok", "fn c(x: &[u8]) { let _: &[u8] = want(x); }").in("local"),
			ev("", "[u8]: Borrow<[u8]>", "Ok", "fn c(x: &[u8]) { let _: &[u8] = want(x); }"),
		}},
		{name: "async_closure_fn_traits", decls: `
struct NC;
fn once<F: FnOnce() -> T, T>(f: F) -> T;
fn need_fn<F: Fn() -> T, T>(f: F);
fn need_fn_mut<F: FnMut() -> T, T>(f: F);
`, setup: func(w *world) {
			u8r := ty.NewRef(ty.Types.U8, ty.Immut)
			w.namedTys["AFn"] = w.asyncClosure(ty.FromClosureKind(ty.ClosureFn), nil, ty.Types.Unit, nil, nil)
			w.namedTys["AFnCap"] = w.asyncClosure(ty.FromClosureKind(ty.ClosureFn), nil, ty.Types.U8, []*ty.Ty{u8r}, []*ty.Ty{u8r})
			w.namedTys["AOnce"] = w.asyncClosure(ty.FromClosureKind(ty.ClosureFnOnce), nil, ty.Types.Unit, []*ty.Ty{w.parseTy(nil, "NC")}, []*ty.Ty{w.parseTy(nil, "NC")})
		}, checks: []ck{
			ev("", "AFn: FnOnce()", "Ok", "fn c() { let c = async || {}; let _f = once(c); }"),
			ev("", "AFn: Fn()", "Ok", "fn c() { let c = async || {}; need_fn(c); }"),
			ev("", "AFnCap: FnMut()", "Ok", "fn c(x: &u8) { let c = async || { *x }; need_fn_mut(c); }"),
			ev("", "AOnce: FnOnce()", "Ok", "fn c() { let s = NC; let c = async move || { drop(s); }; let _f = once(c); }"),
			ev("", "AOnce: Fn()", "Err", "fn c() { let s = NC; let c = async move || { drop(s); }; need_fn(c); }").bad_(),
		}},
		{name: "iterator_adaptor_chain", decls: iter5, checks: []ck{
			nm("", "<Map<Filter<Rev<Enumerate<Take<VecIntoIter<u8>>>>, keep>, to_u16> as Iter>::Item", "u16",
				"fn c(x: <Map<Filter<Rev<Enumerate<Take<VecIntoIter<u8>>>>, fn(&(usize, u8)) -> bool>, fn((usize, u8)) -> u16> as Iter>::Item) -> u16 { x }"),
			nm("", "<Filter<Enumerate<VecIntoIter<u8>>, keep> as Iter>::Item", "(usize, u8)",
				"fn c(x: <Filter<Enumerate<VecIntoIter<u8>>, fn(&(usize, u8)) -> bool> as Iter>::Item) -> (usize, u8) { x }"),
			ev("", "Map<VecIntoIter<u16>, to_u16>: Iter", "Err",
				"fn c() { fn n<I: Iter>() {} n::<Map<VecIntoIter<u16>, fn((usize, u8)) -> u16>>(); }").bad_(),
			ful("", "ok",
				"fn c() { fn n<I: Iter>() {} n::<Map<Enumerate<VecIntoIter<u8>>, fn((usize, u8)) -> u16>>(); }", "Map<Enumerate<VecIntoIter<u8>>, to_u16>: Iter"),
		}},
		{name: "coroutine_clone_witness", decls: `
#![feature(coroutine_clone)]
struct NC;
fn need_clone<T: Clone>(t: T);
fn need_copy<T: Copy>(t: T);
fn need_send<T: Send>(t: T);
fn need_unpin<T: Unpin>(t: T);
struct Rc<T>(*const T);
impl<T> !Send for Rc<T> {}
`, setup: func(w *world) {
			w.features = []string{"coroutine_clone"}
			u8s := []*ty.Ty{ty.Types.U8}
			nc := []*ty.Ty{w.parseTy(nil, "NC")}
			w.namedTys["GCopy"] = w.coroutineWith(plain, u8s, u8s, ty.Types.Unit, ty.Types.U8, ty.Types.Unit)
			w.namedTys["GUpNC"] = w.coroutineWith(plain, nc, nil, ty.Types.Unit, ty.Types.U8, ty.Types.Unit)
			w.namedTys["GSavedNC"] = w.coroutineWith(plain, nil, nc, ty.Types.Unit, ty.Types.U8, ty.Types.Unit)
			w.namedTys["GStatic"] = w.coroutineWith(static, nil, nil, ty.Types.Unit, ty.Types.U8, ty.Types.Unit)
			w.namedTys["GRc"] = w.coroutineWith(plain, nil, []*ty.Ty{w.parseTy(nil, "Rc<u8>")}, ty.Types.Unit, ty.Types.U8, ty.Types.Unit)
		}, checks: []ck{
			ev("", "GCopy: Copy", "Ok", "fn c() { let x = 1u8; need_copy(#[coroutine] move || { let y = x; yield 1u8; let _ = y; }); }"),
			ev("", "GCopy: Clone", "Ok", "fn c() { let x = 1u8; need_clone(#[coroutine] move || { let y = x; yield 1u8; let _ = y; }); }"),
			ev("", "GUpNC: Clone", "Err", "fn c() { let x = NC; need_clone(#[coroutine] move || { let _ = &x; yield 1u8; }); }").bad_(),
			ev("", "GSavedNC: Clone", "Err", "fn c() { need_clone(#[coroutine] || { let y = NC; yield 1u8; let _ = &y; }); }").bad_(),
			ev("", "GStatic: Clone", "Err", "fn c() { need_clone(#[coroutine] static || { yield 1u8; }); }").bad_(),
			ev("", "GStatic: Unpin", "Err", "fn c() { need_unpin(#[coroutine] static || { yield 1u8; }); }").bad_(),
			ev("", "GCopy: Unpin", "Ok", "fn c() { need_unpin(#[coroutine] || { yield 1u8; }); }"),
			// Deliberate deviation: auto traits of coroutines hold without
			// inspecting the witness (rustc rejects this program).
			ev("", "GRc: Send", "Ok", "fn c() { need_send(#[coroutine] || { let r = Rc::<u8>(std::ptr::null()); yield 1u8; let _ = &r; }); }").bad_(),
			nm("", "<GCopy as Coroutine<()>>::Yield", "u8", "fn y<G: Coroutine<(), Yield = Y>, Y>(_: G) -> PhantomData<Y> { PhantomData } fn c() { let _: PhantomData<u8> = y(#[coroutine] || { yield 1u8; }); }"),
		}},
		{name: "ambiguity_then_unify", decls: `
trait Display {}
trait ToString {}
struct S;
impl Display for S {}
impl<T: Display + ?Sized> ToString for T {}
struct Vec<T>(*const T);
trait Iter { type Item; }
impl<T> Iter for Vec<T> { type Item = T; }
fn mk<T>() -> T;
fn need_ts_ref<T: ToString>(t: &T);
fn item_is_u8<I: Iter<Item = u8>>(i: &I);
`, checks: []ck{
			ful("", "stalled(1) ok ?0=S", "fn c() { let x = mk(); need_ts_ref(&x); let _: &S = &x; }", "?0: ToString", "?0 := S"),
			ful("", "stalled(1) select ?0=Vec<u8>", "fn c() { let x = mk(); need_ts_ref(&x); let _: &Vec<u8> = &x; }", "?0: ToString", "?0 := Vec<u8>").bad_(),
			ful("", "stalled(1) ok ?0=Vec<u8> ?1=u8", "fn c() { let x = mk(); item_is_u8(&x); let _: &Vec<_> = &x; }", "<?0 as Iter>::Item == u8", "?0 := Vec<?1>"),
			ful("", "stalled(1) project ?0=Vec<u16>", "fn c() { let x = mk(); item_is_u8(&x); let _: &Vec<u16> = &x; }", "<?0 as Iter>::Item == u8", "?0 := Vec<u16>").bad_(),
		}},
		{name: "overflow", decls: `
trait Ovf {}
struct Wr<T>(T);
impl<T> Ovf for T where Wr<T>: Ovf {}
fn need_ovf<T: Ovf>();
`, checks: []ck{
			ev("", "u8: Ovf", "panic: unsupported: overflow evaluating the requirement", "fn c() { need_ovf::<u8>(); }").bad_(),
		}},
		{name: "conditional_auto_impl", decls: `
struct MyArc<T: ?Sized>(*const T);
unsafe impl<T: ?Sized + Send + Sync> Send for MyArc<T> {}
struct Cell<T>(T);
impl<T> !Sync for Cell<T> {}
struct Rc<T>(*const T);
impl<T> !Send for Rc<T> {}
fn need_send<T: Send + ?Sized>();
fn need_sync<T: Sync + ?Sized>();
fn gs<T: Send + Sync>();
`, checks: []ck{
			ev("", "MyArc<u8>: Send", "Ok", "fn c() { need_send::<MyArc<u8>>(); }"),
			ev("", "MyArc<Cell<u8>>: Send", "Err", "fn c() { need_send::<MyArc<Cell<u8>>>(); }").bad_(),
			ev("", "MyArc<[u8]>: Send", "Ok", "fn c() { need_send::<MyArc<[u8]>>(); }"),
			ev("", "Cell<u8>: Send", "Ok", "fn c() { need_send::<Cell<u8>>(); }"),
			ev("", "Cell<u8>: Sync", "Err", "fn c() { need_sync::<Cell<u8>>(); }").bad_(),
			ev("", "&Cell<u8>: Send", "Err", "fn c() { need_send::<&'static Cell<u8>>(); }").bad_(),
			ev("", "&u8: Send", "Ok", "fn c() { need_send::<&'static u8>(); }"),
			ev("gs", "MyArc<(T, u8)>: Send", "Ok", "fn c<T: Send + Sync>() { need_send::<MyArc<(T, u8)>>(); }"),
			ev("", "MyArc<Rc<u8>>: Send", "Err", "fn c() { need_send::<MyArc<Rc<u8>>>(); }").bad_(),
		}},
		{name: "supertrait_bindings", decls: `
trait Deref { type Target: ?Sized; }
trait DerefMut: Deref {}
struct B<T>(T);
impl<T> Deref for B<T> { type Target = T; }
impl<T> DerefMut for B<T> {}
fn dm<T: DerefMut<Target = u8>>();
fn d<T: DerefMut>();
`, checks: []ck{
			nm("dm", "<T as Deref>::Target", "u8", "fn c<T: DerefMut<Target = u8>>(x: <T as Deref>::Target) -> u8 { x }"),
			ev("d", "T: Deref", "Ok", "fn c<T: DerefMut>() { fn n<X: Deref>() {} n::<T>(); }"),
			sel("d", "T: Deref", "param", "fn c<T: DerefMut>() { fn n<X: Deref>() {} n::<T>(); }"),
			nm("d", "<B<T> as Deref>::Target", "T", "fn c<T: DerefMut>(x: <B<T> as Deref>::Target) -> T { x }"),
			ev("", "B<u8>: DerefMut", "Ok", "fn c() { fn n<X: DerefMut>() {} n::<B<u8>>(); }"),
		}},
		{name: "coherence_no_overlap", decls: `
trait Tr {}
struct MyString;
struct Vec<T>(*const T);
impl<T: Copy> Tr for T {}
impl Tr for MyString {}
impl<T> Tr for Vec<T> {}
trait Other {}
struct W<A, B>(A, B);
impl<T: Other> Tr for W<T, MyString> {}
impl<T: Other> Tr for Box<W<T, u8>> {}
`, checks: []ck{
			ovl("0", "1", "none", "fn c() {}"),
			ovl("0", "2", "none", "fn c() {}"),
			ovl("1", "2", "none", "fn c() {}"),
			ovl("0", "3", "none", "fn c() {}"),
			ovl("0", "4", "none", "fn c() {}"),
			ovl("2", "4", "none", "fn c() {}"),
		}},
		{name: "coherence_overlap_tuple_upstream", declsBad: true, decls: `
trait Tr {}
struct MyString;
trait Other {}
impl<T: Copy> Tr for T {}
impl<T: Other> Tr for (T, MyString) {}
`, checks: []ck{
			ovl("0", "1", "overlap (_, MyString)", ""),
		}},
		{name: "coherence_overlap_array_upstream", declsBad: true, decls: `
trait Tr {}
struct MyString;
impl<T: Copy> Tr for T {}
impl Tr for [MyString; 2] {}
`, checks: []ck{
			ovl("0", "1", "overlap [MyString; 2]", ""),
		}},
		{name: "coherence_downstream", declsBad: true, decls: `
trait Tr {}
trait Mine {}
impl<T: Mine> Tr for T {}
impl<T> Tr for Box<T> {}
`, checks: []ck{
			ovl("0", "1", "overlap Box<_>", ""),
		}},
		{name: "coherence_overlap_u8", declsBad: true, decls: `
trait Tr {}
impl<T: Copy> Tr for T {}
impl Tr for u8 {}
`, checks: []ck{
			ovl("0", "1", "overlap u8", ""),
		}},
		{name: "coherence_overlap_generic", declsBad: true, decls: `
trait Tr<U> {}
struct Vec<T>(*const T);
impl<T> Tr<u8> for Vec<T> {}
impl<T> Tr<T> for Vec<u16> {}
`, checks: []ck{
			ovl("0", "1", "overlap Vec<u16>", ""),
		}},
	}
}
