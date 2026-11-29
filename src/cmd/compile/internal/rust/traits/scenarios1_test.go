package traits

func allScenarios() []scenario {
	var out []scenario
	out = append(out, scenarios1()...)
	out = append(out, scenarios2()...)
	out = append(out, scenarios3()...)
	return out
}

func scenarios1() []scenario {
	return []scenario{
		{name: "blanket_to_string", decls: `
trait Display {}
trait ToString {}
struct S;
struct NoDisplay;
struct W<T>(T);
impl Display for S {}
impl<T: Display> Display for W<T> {}
impl<T: Display + ?Sized> ToString for T {}
impl Display for str {}
fn need_to_string<T: ToString + ?Sized>();
fn generic<T: Display>();
`, checks: []ck{
			sel("", "S: ToString", "impl#2[S]", "fn c() { need_to_string::<S>(); }"),
			ev("", "W<W<S>>: ToString", "Ok", "fn c() { need_to_string::<W<W<S>>>(); }"),
			ev("", "NoDisplay: ToString", "Err", "fn c() { need_to_string::<NoDisplay>(); }").bad_(),
			ev("", "W<NoDisplay>: ToString", "Err", "fn c() { need_to_string::<W<NoDisplay>>(); }").bad_(),
			ev("", "str: ToString", "Ok", "fn c() { need_to_string::<str>(); }"),
			sel("generic", "T: ToString", "impl#2[T]", "fn c<T: Display>() { need_to_string::<T>(); }"),
			ev("generic", "W<T>: ToString", "Ok", "fn c<T: Display>() { need_to_string::<W<T>>(); }"),
			sel("", "?0: ToString", "ambiguous", "fn c() { need_to_string::<_>(); }").bad_(),
		}},
		{name: "iterator_chain", decls: `
trait Iter { type Item; }
trait IntoIter { type Item; type IntoIt: Iter<Item = Self::Item>; }
struct Vec<T>(*const T);
struct VecIntoIter<T>(*const T);
struct Map<I, F>(I, F);
struct Rev<I>(I);
struct Enumerate<I>(I);
impl<T> Iter for VecIntoIter<T> { type Item = T; }
impl<T> IntoIter for Vec<T> { type Item = T; type IntoIt = VecIntoIter<T>; }
impl<I: Iter> IntoIter for I { type Item = <I as Iter>::Item; type IntoIt = I; }
impl<I: Iter> Iter for Rev<I> { type Item = <I as Iter>::Item; }
impl<I: Iter> Iter for Enumerate<I> { type Item = (usize, <I as Iter>::Item); }
fn gen_iter<I: Iter<Item = u8>>();
fn gen_into<C: IntoIter>();
`, checks: []ck{
			nm("", "<VecIntoIter<u8> as Iter>::Item", "u8", "fn c() { let _: <VecIntoIter<u8> as Iter>::Item = 0u8; }"),
			nm("", "<Vec<u16> as IntoIter>::IntoIt", "VecIntoIter<u16>", "fn c(x: VecIntoIter<u16>) -> <Vec<u16> as IntoIter>::IntoIt { x }"),
			nm("", "<<Vec<u16> as IntoIter>::IntoIt as Iter>::Item", "u16", "fn c() { let _: <<Vec<u16> as IntoIter>::IntoIt as Iter>::Item = 0u16; }"),
			nm("", "<Rev<Enumerate<VecIntoIter<bool>>> as Iter>::Item", "(usize, bool)", "fn c() { let _: <Rev<Enumerate<VecIntoIter<bool>>> as Iter>::Item = (0usize, true); }"),
			nm("", "<Rev<VecIntoIter<i8>> as IntoIter>::Item", "i8", "fn c() { let _: <Rev<VecIntoIter<i8>> as IntoIter>::Item = 0i8; }"),
			nm("gen_iter", "<Rev<I> as Iter>::Item", "u8", "fn c<I: Iter<Item = u8>>(x: <Rev<I> as Iter>::Item) -> u8 { x }"),
			nm("gen_iter", "<I as Iter>::Item", "u8", "fn c<I: Iter<Item = u8>>(x: <I as Iter>::Item) -> u8 { x }"),
			nm("gen_into", "<C as IntoIter>::Item", "<C as IntoIter>::Item", "fn c<C: IntoIter>(x: <C as IntoIter>::Item) -> <C as IntoIter>::Item { x }"),
			nm("gen_into", "<<C as IntoIter>::IntoIt as Iter>::Item", "<C as IntoIter>::Item", "fn c<C: IntoIter>(x: <<C as IntoIter>::IntoIt as Iter>::Item) -> <C as IntoIter>::Item { x }"),
			ful("", "ok ?0=VecIntoIter<u8>", "fn want<T: IntoIter<IntoIt = U>, U>(_: PhantomData<T>) -> PhantomData<U> { PhantomData }\nfn c() { let x = want(PhantomData::<Vec<u8>>); let _: PhantomData<VecIntoIter<u8>> = x; }", "<Vec<u8> as IntoIter>::IntoIt == ?0"),
			ful("", "project", "fn c() { let _: <VecIntoIter<u8> as Iter>::Item = 0u16; }", "<VecIntoIter<u8> as Iter>::Item == u16").bad_(),
		}},
		{name: "deref_chain", decls: `
trait Deref { type Target: ?Sized; }
struct Rc<T: ?Sized>(*const T);
struct Str;
struct Strg(Str);
impl<T: ?Sized> Deref for Rc<T> { type Target = T; }
impl Deref for Strg { type Target = Str; }
impl<T: ?Sized> Deref for &T { type Target = T; }
`, checks: []ck{
			nm("", "<Rc<Strg> as Deref>::Target", "Strg", "fn c(x: Strg) -> <Rc<Strg> as Deref>::Target { x }"),
			nm("", "<<Rc<Strg> as Deref>::Target as Deref>::Target", "Str", "fn c(x: Str) -> <<Rc<Strg> as Deref>::Target as Deref>::Target { x }"),
			nm("", "<&[u8] as Deref>::Target", "[u8]", "fn c(x: &[u8]) -> &<&[u8] as Deref>::Target { x }"),
			ev("", "Rc<[u8]>: Deref", "Ok", "fn need<T: Deref + ?Sized>() {} fn c() { need::<Rc<[u8]>>(); }"),
			ev("", "Str: Deref", "Err", "fn need<T: Deref + ?Sized>() {} fn c() { need::<Str>(); }").bad_(),
		}},
		{name: "from_into", decls: `
trait From<T>: Sized {}
trait Into<T>: Sized {}
impl<T> From<T> for T {}
impl<T, U: From<T>> Into<U> for T {}
struct A;
struct B;
impl From<A> for B {}
impl From<u8> for u32 {}
impl From<u16> for u32 {}
fn need_into<T: Into<U>, U>();
`, checks: []ck{
			sel("", "A: Into<B>", "impl#1[A, B]", "fn c() { need_into::<A, B>(); }"),
			ev("", "A: Into<A>", "Ok", "fn c() { need_into::<A, A>(); }"),
			ev("", "B: Into<A>", "Err", "fn c() { need_into::<B, A>(); }").bad_(),
			sel("", "B: From<A>", "impl#2[]", "fn need<T: From<U>, U>() {} fn c() { need::<B, A>(); }"),
			sel("", "u32: From<?0>", "ambiguous", "fn need<T: From<U>, U>() {} fn c() { need::<u32, _>(); }").bad_(),
			ful("", "ambiguity,ambiguity ?0=_", "fn into_<T: Into<U>, U>(_: T) {} fn c() { into_(A); }", "A: Into<?0>").bad_(),
			ev("", "u8: Into<u32>", "Ok", "fn c() { need_into::<u8, u32>(); }"),
			ev("", "u32: Into<u8>", "Err", "fn c() { need_into::<u32, u8>(); }").bad_(),
		}},
		{name: "param_env_shadows_impl", decls: `
trait Tr { type A; }
struct S;
impl<T> Tr for T { type A = u8; }
fn with_bound<T: Tr<A = u16>>();
fn plain<T>();
`, checks: []ck{
			sel("with_bound", "T: Tr", "param", "fn c<T: Tr<A = u16>>() { fn n<X: Tr>() {} n::<T>(); }"),
			nm("with_bound", "<T as Tr>::A", "u16", "fn c<T: Tr<A = u16>>(x: <T as Tr>::A) -> u16 { x }"),
			nm("plain", "<T as Tr>::A", "u8", "fn c<T>(x: <T as Tr>::A) -> u8 { x }"),
			nm("", "<S as Tr>::A", "u8", "fn c(x: <S as Tr>::A) -> u8 { x }"),
		}},
		{name: "int_var_self", decls: `
trait One {}
trait Two {}
trait Spec {}
impl One for u8 {}
impl Two for u8 {}
impl Two for i32 {}
impl Spec for String {}
struct String;
`, checks: []ck{
			ful("", "ok", "fn one<T: One>(x: T) -> T { x }\nfn c() { let _x = one(1); }", "?int: One"),
			sel("", "?int: Two", "ambiguous", "fn two<T: Two>(x: T) -> T { x }\nfn c() { let x = two(1); let _: u8 = x; let y = two(1); let _: i32 = y; }"),
			ev("", "?int: Spec", "Err", "fn spec<T: Spec>(x: T) -> T { x }\nfn c() { spec(1); }").bad_(),
			ev("", "?float: One", "Err", "fn one<T: One>(x: T) -> T { x }\nfn c() { one(1.0); }").bad_(),
		}},
		{name: "builtin_copy_clone", decls: `
struct NC;
#[derive(Clone, Copy)]
struct C;
fn need_copy<T: Copy>();
fn need_clone<T: Clone>();
fn gn<T>();
fn gen_copy<T: Copy>();
`, checks: []ck{
			ev("", "(C, i32, &NC): Copy", "Ok", "fn c() { need_copy::<(C, i32, &NC)>(); }"),
			ev("", "(C, NC): Copy", "Err", "fn c() { need_copy::<(C, NC)>(); }").bad_(),
			ev("", "[NC; 4]: Copy", "Err", "fn c() { need_copy::<[NC; 4]>(); }").bad_(),
			ev("", "fn(NC) -> NC: Copy", "Ok", "fn c() { need_copy::<fn(NC) -> NC>(); }"),
			ev("", "gn<NC>: Clone", "Ok", "fn c() { fn need_val<T: Clone>(_: T) {} need_val(gn::<NC>); }"),
			ev("", "&mut C: Copy", "Err", "fn c() { need_copy::<&'static mut C>(); }").bad_(),
			ev("gn", "(T,): Clone", "Err", "fn c<T>() { need_clone::<(T,)>(); }").bad_(),
			ev("gen_copy", "(T, T): Clone", "Ok", "fn c<T: Copy>() { need_clone::<(T, T)>(); }"),
			sel("", "(C, C): Clone", "builtin", "fn c() { need_clone::<(C, C)>(); }"),
		}},
		{name: "sized_all_kinds", decls: `
struct Tail<T: ?Sized> { a: u8, t: T }
struct Plain { a: u8 }
trait Tr {}
fn need_sized<T>();
fn gn<T: ?Sized>();
fn gen_sized<T>();
`, checks: []ck{
			ev("", "u8: Sized", "Ok", "fn c() { need_sized::<u8>(); }"),
			ev("", "[u8]: Sized", "Err", "fn c() { need_sized::<[u8]>(); }").bad_(),
			ev("", "str: Sized", "Err", "fn c() { need_sized::<str>(); }").bad_(),
			ev("", "dyn Tr: Sized", "Err", "fn c() { need_sized::<dyn Tr>(); }").bad_(),
			ev("", "Tail<u8>: Sized", "Ok", "fn c() { need_sized::<Tail<u8>>(); }"),
			ev("", "Tail<[u8]>: Sized", "Err", "fn c() { need_sized::<Tail<[u8]>>(); }").bad_(),
			ev("", "(u8, [u8]): Sized", "Err", "fn c() { need_sized::<(u8, [u8])>(); }").bad_(),
			ev("", "&[u8]: Sized", "Ok", "fn c() { need_sized::<&[u8]>(); }"),
			ev("gn", "T: Sized", "Err", "fn c<T: ?Sized>() { need_sized::<T>(); }").bad_(),
			ev("gen_sized", "Tail<T>: Sized", "Ok", "fn c<T>() { need_sized::<Tail<T>>(); }"),
			ev("", "[Plain; 3]: Sized", "Ok", "fn c() { need_sized::<[Plain; 3]>(); }"),
			ev("", "[u8]: MetaSized", "Ok", "fn c() { fn m<T: ?Sized>() {} m::<[u8]>(); }"),
		}},
		{name: "auto_traits", decls: `
struct Rc<T>(*const T);
impl<T> !Send for Rc<T> {}
struct Ptr(*const u8);
unsafe impl Send for Ptr {}
struct Node { next: Option<Box<Node>>, v: u32 }
struct HoldsRc { r: Rc<u8> }
struct Gen<T>(T);
struct Phantom<T>(PhantomData<T>);
fn need_send<T: Send + ?Sized>();
fn gn<T>();
fn gen_send<T: Send>();
trait Tr {}
`, checks: []ck{
			ev("", "Node: Send", "Ok", "fn c() { need_send::<Node>(); }"),
			ev("", "HoldsRc: Send", "Err", "fn c() { need_send::<HoldsRc>(); }").bad_(),
			ev("", "Rc<u8>: Send", "Err", "fn c() { need_send::<Rc<u8>>(); }").bad_(),
			ev("", "Ptr: Send", "Ok", "fn c() { need_send::<Ptr>(); }"),
			ev("", "*const u8: Send", "Err", "fn c() { need_send::<*const u8>(); }").bad_(),
			ev("", "Gen<Gen<(u8, [u16; 4])>>: Send", "Ok", "fn c() { need_send::<Gen<Gen<(u8, [u16; 4])>>>(); }"),
			ev("", "Phantom<Rc<u8>>: Send", "Err", "fn c() { need_send::<Phantom<Rc<u8>>>(); }").bad_(),
			ev("gn", "Gen<T>: Send", "Err", "fn c<T>() { need_send::<Gen<T>>(); }").bad_(),
			ev("gen_send", "Gen<(T, u8)>: Send", "Ok", "fn c<T: Send>() { need_send::<Gen<(T, u8)>>(); }"),
			ev("", "[Node]: Send", "Ok", "fn c() { need_send::<[Node]>(); }"),
			ev("", "dyn Tr + Send: Send", "Ok", "fn c() { need_send::<dyn Tr + Send>(); }"),
		}},
	}
}
