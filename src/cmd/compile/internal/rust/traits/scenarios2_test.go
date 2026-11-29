package traits

import "cmd/compile/internal/rust/ty"

func scenarios2() []scenario {
	return []scenario{
		{name: "fn_traits", decls: `
struct NC;
fn plus(x: u8) -> u8;
fn need_fn<F: Fn(u8) -> u16>(f: F);
`, setup: func(w *world) {
			w.namedTys["CFn"] = w.closure(ty.FromClosureKind(ty.ClosureFn), []*ty.Ty{ty.Types.U8}, ty.Types.U16)
			w.namedTys["CMut"] = w.closure(ty.FromClosureKind(ty.ClosureFnMut), []*ty.Ty{ty.Types.U8}, ty.Types.U16, ty.Types.U16)
			w.namedTys["COnce"] = w.closure(ty.FromClosureKind(ty.ClosureFnOnce), []*ty.Ty{ty.Types.U8}, ty.Types.U16, w.parseTy(nil, "NC"))
			w.namedTys["CCopy"] = w.closure(ty.FromClosureKind(ty.ClosureFn), nil, ty.Types.U8, ty.Types.U8)
		}, checks: []ck{
			ev("", "CFn: Fn(u8) -> u16", "Ok", "fn c() { need_fn(|x: u8| x as u16); }"),
			sel("", "CFn: Fn(u8)", "builtin", "fn c() { need_fn(|x: u8| x as u16); }"),
			ev("", "CMut: Fn(u8)", "Err", "fn c() { let mut n = 0u16; let f = move |x: u8| { n += x as u16; n }; need_fn(f); }").bad_(),
			ev("", "CMut: FnMut(u8)", "Ok", "fn need<F: FnMut(u8) -> u16>(_: F) {} fn c() { let mut n = 0u16; need(move |x: u8| { n += x as u16; n }); }"),
			ev("", "COnce: FnMut(u8)", "Err", "fn need<F: FnMut(u8) -> u16>(_: F) {} fn c() { let s = NC; let f = move |x: u8| { drop(s); 0 }; need(f); }").bad_(),
			ev("", "COnce: FnOnce(u8)", "Ok", "fn need<F: FnOnce(u8) -> u16>(_: F) {} fn c() { let s = NC; need(move |x: u8| { drop(s); 0 }); }"),
			nm("", "<CFn as FnOnce<(u8,)>>::Output", "u16", "fn out<F: FnOnce(u8) -> R, R>(f: F) -> R { f(0) } fn c() { let _: u16 = out(|x: u8| x as u16); }"),
			ev("", "plus: Fn(u8)", "Ok", "fn need<F: Fn(u8) -> u8>(_: F) {} fn c() { need(plus); }"),
			nm("", "<plus as FnOnce<(u8,)>>::Output", "u8", "fn out<F: FnOnce(u8) -> R, R>(f: F) -> R { f(0) } fn c() { let _: u8 = out(plus); }"),
			ev("", "fn(u8) -> u8: Fn(u8)", "Ok", "fn need<F: Fn(u8) -> u8>(_: F) {} fn c(f: fn(u8) -> u8) { need(f); }"),
			ev("", "unsafe fn(u8) -> u8: FnOnce(u8)", "Err", "fn need<F: FnOnce(u8) -> u8>(_: F) {} fn c(f: unsafe fn(u8) -> u8) { need(f); }").bad_(),
			ev("", "extern \"C\" fn(u8) -> u8: Fn(u8)", "Ok", "fn need<F: Fn(u8) -> u8>(_: F) {} fn c(f: extern \"C\" fn(u8) -> u8) { need(f); }"),
			ev("", "fn(u8) -> u8: Fn(u16)", "Err", "fn need<F: Fn(u16) -> u8>(_: F) {} fn c(f: fn(u8) -> u8) { need(f); }").bad_(),
			ev("", "&CFn: Fn(u8)", "Ok", "fn c() { let f = |x: u8| x as u16; need_fn(&f); }"),
			nm("", "<&CFn as FnOnce<(u8,)>>::Output", "u16", "fn out<F: FnOnce(u8) -> R, R>(f: F) -> R { f(0) } fn c() { let f = |x: u8| x as u16; let _: u16 = out(&f); }"),
			ev("", "Box<dyn Fn(u8) -> u16>: Fn(u8)", "Ok", "fn c(b: Box<dyn Fn(u8) -> u16>) { need_fn(b); }"),
			nm("", "<Box<dyn Fn(u8) -> u16> as FnOnce<(u8,)>>::Output", "u16", "fn out<F: FnOnce(u8) -> R, R>(f: F) -> R { f(0) } fn c(b: Box<dyn Fn(u8) -> u16>) { let _: u16 = out(b); }"),
			ev("", "dyn Fn(u8) -> u16: FnMut(u8)", "Ok", "fn need<F: FnMut(u8) -> u16 + ?Sized>() {} fn c() { need::<dyn Fn(u8) -> u16>(); }"),
			ev("", "CCopy: Copy", "Ok", "fn need<T: Copy>(_: T) {} fn c() { let x = 1u8; need(move || x); }"),
			ev("", "COnce: Clone", "Err", "fn need<T: Clone>(_: T) {} fn c() { let s = NC; need(move |x: u8| { drop(s); 0u16 }); }").bad_(),
		}},
		{name: "unsizing", decls: `
struct MyBox<T: ?Sized>(*const T);
impl<T: ?Sized + Unsize<U>, U: ?Sized> CoerceUnsized<MyBox<U>> for MyBox<T> {}
trait Tr {}
trait Super {}
trait Sub: Super {}
trait Other {}
struct S;
struct S2;
impl Tr for S {}
impl Super for S {}
impl Sub for S {}
struct Wrap<T: ?Sized> { a: u8, t: T }
#[rustc_dyn_incompatible_trait] trait NoDyn {}
impl NoDyn for S {}
fn need_unsize<T: ?Sized + Unsize<U>, U: ?Sized>();
`, checks: []ck{
			ev("", "[u8; 4]: Unsize<[u8]>", "Ok", "fn c() { need_unsize::<[u8; 4], [u8]>(); }"),
			ev("", "[u8; 4]: Unsize<[u16]>", "Err", "fn c() { need_unsize::<[u8; 4], [u16]>(); }").bad_(),
			ev("", "Box<[u8; 4]>: CoerceUnsized<Box<[u8]>>", "Ok", "fn c(b: Box<[u8; 4]>) -> Box<[u8]> { b }"),
			ev("", "&S: CoerceUnsized<&dyn Tr>", "Ok", "fn c(x: &S) -> &dyn Tr { x }"),
			ev("", "&S2: CoerceUnsized<&dyn Tr>", "Err", "fn c(x: &S2) -> &dyn Tr { x }").bad_(),
			ev("", "S: Unsize<dyn Sub + Send>", "Ok", "fn c() { need_unsize::<S, dyn Sub + Send>(); }"),
			sel("", "dyn Sub: Unsize<dyn Super>", "upcast(1)", "fn c(x: &dyn Sub) -> &dyn Super { x }"),
			ev("", "&dyn Sub: CoerceUnsized<&dyn Super>", "Ok", "fn c(x: &dyn Sub) -> &dyn Super { x }"),
			ev("", "dyn Sub + Send: Unsize<dyn Sub>", "Ok", "fn c(x: &(dyn Sub + Send)) -> &dyn Sub { x }"),
			ev("", "dyn Sub: Unsize<dyn Sub + Send>", "Err", "fn c(x: &dyn Sub) -> &(dyn Sub + Send) { x }").bad_(),
			ev("", "dyn Tr: Unsize<dyn Super>", "Err", "fn c(x: &dyn Tr) -> &dyn Super { x }").bad_(),
			ev("", "Wrap<[u8; 2]>: Unsize<Wrap<[u8]>>", "Ok", "fn c(x: &Wrap<[u8; 2]>) -> &Wrap<[u8]> { x }"),
			ev("", "MyBox<S>: CoerceUnsized<MyBox<dyn Tr>>", "Ok", "fn c(x: MyBox<S>) -> MyBox<dyn Tr> { x }"),
			ev("", "Box<Box<S>>: CoerceUnsized<Box<Box<dyn Tr>>>", "Err", "fn c(x: Box<Box<S>>) -> Box<Box<dyn Tr>> { x }").bad_(),
			sel("", "S: Unsize<dyn NoDyn>", "error(dyn-incompatible NoDyn)", "fn c(x: &S) -> &dyn NoDyn { x }").bad_(),
		}},
		{name: "object_candidates", decls: `
trait Super { type A; }
trait Sub: Super<A = u8> {}
trait Other {}
fn need_super<T: Super + ?Sized>();
`, checks: []ck{
			sel("", "dyn Sub<A = u8>: Super", "object(1)", "fn c() { need_super::<dyn Sub<A = u8>>(); }"),
			nm("", "<dyn Sub<A = u8> as Super>::A", "u8", "fn c(x: <dyn Sub<A = u8> as Super>::A) -> u8 { x }"),
			ev("", "dyn Other: Super", "Err", "fn c() { need_super::<dyn Other>(); }").bad_(),
			nm("", "<dyn Super<A = u16> as Super>::A", "u16", "fn c(x: <dyn Super<A = u16> as Super>::A) -> u16 { x }"),
			sel("", "dyn Other + Send: Send", "builtin", "fn need<T: Send + ?Sized>() {} fn c() { need::<dyn Other + Send>(); }"),
			ev("", "dyn Other: Send", "Err", "fn need<T: Send + ?Sized>() {} fn c() { need::<dyn Other>(); }").bad_(),
		}},
		{name: "specialization", decls: `
trait Spec { type Out; }
impl<T> Spec for T { default type Out = u8; }
impl Spec for u32 { type Out = u16; }
fn gs<T>();
fn need_spec<T: Spec>();
`, checks: []ck{
			nm("", "<u32 as Spec>::Out", "u16", "fn c(x: <u32 as Spec>::Out) -> u16 { x }"),
			nm("", "<i8 as Spec>::Out", "<i8 as Spec>::Out", "fn c(x: <i8 as Spec>::Out) -> u8 { x }").bad_(),
			nmPost("", "<i8 as Spec>::Out", "u8", "const _: () = assert!(std::mem::size_of::<<i8 as Spec>::Out>() == 1);"),
			nerase("", "<i8 as Spec>::Out", "u8", "const _: () = assert!(std::mem::size_of::<<i16 as Spec>::Out>() == 1);"),
			nmPost("gs", "<T as Spec>::Out", "<T as Spec>::Out", "fn c<T>(x: <T as Spec>::Out) -> u8 { x }").bad_(),
			sel("", "u32: Spec", "impl#1[]", "fn c() { need_spec::<u32>(); }"),
			sel("", "u64: Spec", "impl#0[u64]", "fn c() { need_spec::<u64>(); }"),
		}},
		{name: "where_clause_equalities", decls: `
trait Iter { type Item; }
fn wc<T: Iter<Item = u8>, U: Iter<Item = T>>();
fn wc2<T>() where T: Iter, <T as Iter>::Item: Iter<Item = bool>;
`, checks: []ck{
			nm("wc", "<<U as Iter>::Item as Iter>::Item", "u8", "fn c<T: Iter<Item = u8>, U: Iter<Item = T>>(x: <<U as Iter>::Item as Iter>::Item) -> u8 { x }"),
			nm("wc", "<U as Iter>::Item", "T", "fn c<T: Iter<Item = u8>, U: Iter<Item = T>>(x: <U as Iter>::Item) -> T { x }"),
			nm("wc2", "<<T as Iter>::Item as Iter>::Item", "bool", "fn c<T>(x: <<T as Iter>::Item as Iter>::Item) -> bool where T: Iter, <T as Iter>::Item: Iter<Item = bool> { x }"),
			ev("wc", "T: Iter", "Ok", "fn c<T: Iter<Item = u8>, U: Iter<Item = T>>() { fn n<X: Iter>() {} n::<T>(); }"),
			ful("wc", "project", "fn c<T: Iter<Item = u8>, U: Iter<Item = T>>(x: <T as Iter>::Item) -> u16 { x }", "<T as Iter>::Item == u16").bad_(),
		}},
		{name: "opaque_types", decls: `
trait Display {}
impl Display for u8 {}
fn need_display<T: Display>(t: T);
`, setup: func(w *world) {
			w.opaque("Op", "Display", "u8")
		}, checks: []ck{
			nm("", "Op", "Op", "fn mk() -> impl Display { 0u8 } fn c() { need_display(mk()); }"),
			nmPost("", "Op", "u8", "fn mk() -> impl Display { 0u8 } fn c() { need_display(mk()); }"),
			nerase("", "(Op, Op)", "(u8, u8)", "fn mk() -> impl Display { 0u8 } fn c() { need_display(mk()); }"),
			sel("", "Op: Display", "param", "fn mk() -> impl Display { 0u8 } fn c() { need_display(mk()); }"),
			ev("", "Op: Copy", "Err", "fn mk() -> impl Display { 0u8 } fn need<T: Copy>(_: T) {} fn c() { need(mk()); }").bad_(),
			ev("", "Op: Send", "Ok", "fn mk() -> impl Display { 0u8 } fn need<T: Send>(_: T) {} fn c() { need(mk()); }"),
		}},
		{name: "gat_projection", decls: `
trait Lend { type Item<U>; }
struct L;
impl Lend for L { type Item<U> = (U, u8); }
fn gl<T: Lend>();
`, checks: []ck{
			nm("", "<L as Lend>::Item<u16>", "(u16, u8)", "fn c(x: (u16, u8)) -> <L as Lend>::Item<u16> { x }"),
			nm("", "<L as Lend>::Item<<L as Lend>::Item<bool>>", "((bool, u8), u8)", "fn c(x: ((bool, u8), u8)) -> <L as Lend>::Item<<L as Lend>::Item<bool>> { x }"),
			nm("gl", "<T as Lend>::Item<u8>", "<T as Lend>::Item<u8>", "fn c<T: Lend>(x: <T as Lend>::Item<u8>) -> <T as Lend>::Item<u8> { x }"),
		}},
		{name: "const_generics", decls: `
trait Len { type L; }
impl<const N: usize> Len for [u8; N] { type L = [u16; N]; }
trait Exact {}
impl Exact for [u8; 4] {}
fn need_len<T: Len>();
fn need_exact<T: Exact>();
fn gn<const N: usize>();
`, checks: []ck{
			nm("", "<[u8; 3] as Len>::L", "[u16; 3]", "fn c(x: [u16; 3]) -> <[u8; 3] as Len>::L { x }"),
			ev("", "[u8; 3]: Len", "Ok", "fn c() { need_len::<[u8; 3]>(); }"),
			ev("", "[u16; 3]: Len", "Err", "fn c() { need_len::<[u16; 3]>(); }").bad_(),
			ev("", "[u8; 4]: Exact", "Ok", "fn c() { need_exact::<[u8; 4]>(); }"),
			ev("", "[u8; 5]: Exact", "Err", "fn c() { need_exact::<[u8; 5]>(); }").bad_(),
			nm("gn", "<[u8; N] as Len>::L", "[u16; N]", "fn c<const N: usize>(x: [u16; N]) -> <[u8; N] as Len>::L { x }"),
			ev("gn", "[u8; N]: Exact", "Err", "fn c<const N: usize>() { need_exact::<[u8; N]>(); }").bad_(),
		}},
		{name: "pointee_discriminant", decls: `
enum E { A, B }
struct Tail { a: u8, t: [u16] }
struct Gen<T: ?Sized> { a: u8, t: T }
trait Tr {}
fn gp<T: ?Sized>();
fn gs<T>();
`, checks: []ck{
			nm("", "<E as DiscriminantKind>::Discriminant", "isize", "fn c(x: <E as DiscriminantKind>::Discriminant) -> isize { x }"),
			nm("", "<u32 as DiscriminantKind>::Discriminant", "u8", "fn c(x: <u32 as DiscriminantKind>::Discriminant) -> u8 { x }"),
			nm("", "<?int as DiscriminantKind>::Discriminant", "u8", "fn d<T: DiscriminantKind>(_: &T) -> <T as DiscriminantKind>::Discriminant { loop {} } fn c() { let _: u8 = d(&7); }"),
			nm("", "<?float as DiscriminantKind>::Discriminant", "u8", "fn d<T: DiscriminantKind>(_: &T) -> <T as DiscriminantKind>::Discriminant { loop {} } fn c() { let _: u8 = d(&7.0); }"),
			nm("gs", "<T as DiscriminantKind>::Discriminant", "<T as DiscriminantKind>::Discriminant", "fn c<T>(x: <T as DiscriminantKind>::Discriminant) -> <T as DiscriminantKind>::Discriminant { x }"),
			nm("", "<[u8] as Pointee>::Metadata", "usize", "fn c(x: <[u8] as Pointee>::Metadata) -> usize { x }"),
			nm("", "<u8 as Pointee>::Metadata", "()", "fn c(x: <u8 as Pointee>::Metadata) -> () { x }"),
			nm("", "<str as Pointee>::Metadata", "usize", "fn c(x: <str as Pointee>::Metadata) -> usize { x }"),
			nm("", "<dyn Tr as Pointee>::Metadata", "DynMetadata<dyn Tr>", "fn c(x: <dyn Tr as Pointee>::Metadata) -> DynMetadata<dyn Tr> { x }"),
			nm("", "<Tail as Pointee>::Metadata", "usize", "fn c(x: <Tail as Pointee>::Metadata) -> usize { x }"),
			nm("", "<Gen<Gen<[u8]>> as Pointee>::Metadata", "usize", "fn c(x: <Gen<Gen<[u8]>> as Pointee>::Metadata) -> usize { x }"),
			nm("gp", "<T as Pointee>::Metadata", "<T as Pointee>::Metadata", "fn c<T: ?Sized>(x: <T as Pointee>::Metadata) -> <T as Pointee>::Metadata { x }"),
			nm("gs", "<T as Pointee>::Metadata", "()", "fn c<T>(x: <T as Pointee>::Metadata) -> () { x }"),
			nm("gp", "<Gen<T> as Pointee>::Metadata", "<T as Pointee>::Metadata", "fn c<T: ?Sized>(x: <Gen<T> as Pointee>::Metadata) -> <T as Pointee>::Metadata { x }"),
		}},
		{name: "coroutine_future", decls: `
fn need_future<F: Future<Output = u32>>(f: F);
`, setup: func(w *world) {
			async := ty.CoroutineKind{Tag: ty.DesugaredCoroutine, Desugaring: ty.DesugarAsync, Source: ty.SourceFn}
			w.namedTys["Fut"] = w.coroutine(async, ty.Types.Unit, ty.Types.Unit, ty.Types.U32)
		}, checks: []ck{
			nm("", "<Fut as Future>::Output", "u32", "async fn f() -> u32 { 0 } fn c() { need_future(f()); }"),
			ev("", "Fut: Future", "Ok", "async fn f() -> u32 { 0 } fn c() { need_future(f()); }"),
			ev("", "Fut: Iterator", "Err", "async fn f() -> u32 { 0 } fn need<I: Iterator>(_: I) {} fn c() { need(f()); }").bad_(),
			ev("", "Fut: Unpin", "Err", "async fn f() -> u32 { 0 } fn need<I: Unpin>(_: I) {} fn c() { need(f()); }").bad_(),
			ev("", "Fut: Send", "Ok", "async fn f() -> u32 { 0 } fn need<I: Send>(_: I) {} fn c() { need(f()); }"),
			ev("", "Fut: Sync", "Ok", "async fn f() -> u32 { 0 } fn need<I: Sync>(_: I) {} fn c() { need(f()); }"),
			ev("", "Fut: Clone", "Err", "async fn f() -> u32 { 0 } fn need<I: Clone>(_: I) {} fn c() { need(f()); }").bad_(),
			ev("", "Fut: Sized", "Ok", "async fn f() -> u32 { 0 } fn need<I: Sized>(_: I) {} fn c() { need(f()); }"),
		}},
		{name: "recursion", decls: `
trait Rec {}
struct Wr<T>(T);
impl<T: Rec> Rec for Wr<T> {}
trait Ind {}
impl<T: Ind> Ind for Wr<T> {}
impl<T> Ind for Box<T> where Wr<Box<T>>: Ind {}
fn need_rec<T: Rec>();
fn need_ind<T: Ind>();
`, checks: []ck{
			ev("", "Wr<Wr<u8>>: Rec", "Err", "fn c() { need_rec::<Wr<Wr<u8>>>(); }").bad_(),
			ev("", "Box<u8>: Ind", "AmbigStackDependent", "fn c() { need_ind::<Box<u8>>(); }").bad_(),
		}},
		{name: "marker_and_winnow", decls: `
#[marker] trait Mk {}
impl<T: Copy> Mk for T {}
impl<T: Clone> Mk for T {}
trait Tr {}
struct Vec<T>(*const T);
impl<T> Tr for Vec<T> {}
fn pw<T>() where Vec<T>: Tr;
fn need_mk<T: Mk>();
`, checks: []ck{
			ev("", "u8: Mk", "Ok", "fn c() { need_mk::<u8>(); }"),
			ev("", "Vec<u8>: Mk", "Err", "fn c() { need_mk::<Vec<u8>>(); }").bad_(),
			sel("pw", "Vec<T>: Tr", "param", "fn c<T>() where Vec<T>: Tr { fn n<X: Tr>() {} n::<Vec<T>>(); }"),
			sel("", "Vec<u8>: Tr", "impl#2[u8]", "fn c() { fn n<X: Tr>() {} n::<Vec<u8>>(); }"),
		}},
		{name: "inference_through_projection", decls: `
trait Iter { type Item; }
struct VI<T>(*const T);
impl<T> Iter for VI<T> { type Item = T; }
struct Other;
impl Iter for Other { type Item = u8; }
`, checks: []ck{
			ful("", "ok ?0=u8", "fn item<I: Iter<Item = T>, T>(_: I) -> PhantomData<T> { PhantomData } fn c(v: VI<u8>) { let _: PhantomData<u8> = item(v); }", "<VI<u8> as Iter>::Item == ?0"),
			ful("", "ambiguity ?0=_", "fn want<I: Iter<Item = u8>>(_: PhantomData<I>) {} fn c() { want(PhantomData); }", "<?0 as Iter>::Item == u8").bad_(),
			ful("", "ok ?0=bool", "fn item<I: Iter<Item = T>, T>(_: I) -> PhantomData<T> { PhantomData } fn c(v: VI<bool>) { let _ = item(v); }", "VI<?0>: Iter", "<VI<?0> as Iter>::Item == bool"),
			ful("", "ok", "fn c() { let x: <VI<u16> as Iter>::Item = 0u16; }", "<VI<u16> as Iter>::Item == u16", "VI<u16>: Iter", "Other: Iter"),
		}},
		{name: "tuple_fnptr_traits", decls: `
fn need_tuple<T: Tuple>();
fn need_fnptr<T: FnPtr>();
`, checks: []ck{
			ev("", "(u8, u16): Tuple", "Ok", "fn c() { need_tuple::<(u8, u16)>(); }"),
			ev("", "(): Tuple", "Ok", "fn c() { need_tuple::<()>(); }"),
			ev("", "u8: Tuple", "Err", "fn c() { need_tuple::<u8>(); }").bad_(),
			ev("", "fn(u8) -> u8: FnPtr", "Ok", "fn c() { need_fnptr::<fn(u8) -> u8>(); }"),
			ev("", "u8: FnPtr", "Err", "fn c() { need_fnptr::<u8>(); }").bad_(),
		}},
		{name: "arrays_tuples_clone", decls: `
struct NC;
#[derive(Clone, Copy)]
struct C;
fn need_clone<T: Clone>();
fn need_copy<T: Copy>();
`, checks: []ck{
			ev("", "[NC; 2]: Clone", "Err", "fn c() { need_clone::<[NC; 2]>(); }").bad_(),
			ev("", "[C; 2]: Copy", "Ok", "fn c() { need_copy::<[C; 2]>(); }"),
			ev("", "(C, (C, u8)): Clone", "Ok", "fn c() { need_clone::<(C, (C, u8))>(); }"),
			ev("", "(C, (NC, u8)): Clone", "Err", "fn c() { need_clone::<(C, (NC, u8))>(); }").bad_(),
			ev("", "!: Copy", "Ok", "fn c() { need_copy::<!>(); }"),
			ev("", "[u8]: Clone", "Err", "fn c() { need_clone::<[u8]>(); }").bad_(),
		}},
	}
}
