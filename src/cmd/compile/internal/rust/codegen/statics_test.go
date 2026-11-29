package codegen

// End-to-end tests of statics: immutable and `static mut` data read and
// written from functions, relocations (fn pointer tables, &str arrays, a
// static pointing to another static), zero-initialized statics in .bss,
// #[link_section], foreign statics and extern_weak foreign statics.
//
// Ground truth (rustc --edition 2024, -O and debug agree; the C helper is
// stC below; each section is printed after a "== tag" line):
//
//	#![feature(linkage)]
//	unsafe extern "C" {
//	    fn printf(f: *const u8, ...) -> i32;
//	    fn c_bump_static(k: i32);
//	    static c_ext_static: i32;
//	    #[linkage = "extern_weak"] static missing_weak: *const u8;
//	    static __start_rs_sect: u8;
//	    static __stop_rs_sect: u8;
//	}
//	macro_rules! p { ($f:literal $(, $a:expr)*) => { unsafe { printf(concat!($f, "\0").as_ptr() $(, $a)*); } }; }
//	static GREETING: i32 = 42;
//	static mut COUNTER: i64 = 100;
//	static mut ZBUF: [u64; 512] = [0; 512];
//	fn f1(x: i32) -> i32 { x + 1 }  fn f2(x: i32) -> i32 { x * 2 }  fn f3(x: i32) -> i32 { x - 3 }
//	static TABLE: [fn(i32) -> i32; 3] = [f1, f2, f3];
//	static NAMES: [&str; 3] = ["alpha", "be", "gamma!"];
//	static INNER: u32 = 7;
//	static PTR: &u32 = &INNER;
//	#[unsafe(link_section = "rs_sect")] static mut SECT: u32 = 0xabcd;
//	#[inline(never)] fn greet() -> i32 { GREETING }
//	#[inline(never)] fn bump(k: i64) -> i64 { unsafe { COUNTER += k; COUNTER } }
//
// The main sections are quoted above each test.

import (
	"debug/elf"
	"os/exec"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

const stC = `int c_ext_static = 1234;
void c_bump_static(int k) { c_ext_static += k; }
`

// stPtr returns the constant pointer to static d of type t, as MIR
// spells static accesses: `&T` for immutable statics and `*mut T` for
// `static mut`.
func stPtr(w *world, d base.DefId, t *ty.Ty, mut bool) mir.Operand {
	pt := ty.NewImmRef(t)
	if mut {
		pt = ty.NewMutPtr(t)
	}
	id := w.allocMap().ReserveAndSetStaticAlloc(d)
	return mir.ConstFromScalar(pt, mir.ScalarFromPointer(mir.Pointer{Prov: mir.ProvenanceOf(id)}), base.Span{})
}

// stPlace binds the pointer to static d in a local of s and returns it;
// the static is the place `(*local)`.
func stPlace(s *scB, d base.DefId, t *ty.Ty, mut bool) mir.Local {
	o := stPtr(s.w, d, t, mut)
	return s.let(o.Constant().Ty(), use_(o))
}

// stBytes returns an allocation holding little-endian v in size bytes.
func stBytes(v uint64, size int, align uint64, mut bool) *mir.Allocation {
	b := make([]byte, size)
	for i := range size {
		b[i] = byte(v >> (8 * i))
	}
	return mir.AllocationFromBytes(b, align, mutOf(mut))
}

// stForeign declares a static of an `extern` block.
func stForeign(w *world, name string, t *ty.Ty, linkage middle.Linkage) base.DefId {
	fm := w.tcx.CreateDef(w.root, ty.DefPathData{Kind: ty.DPForeignMod}, middle.DefData{Kind: base.DefForeignMod})
	d := w.tcx.CreateDef(fm, ty.DefPathData{Kind: ty.DPValueNs, Name: name}, middle.DefData{Kind: base.DefStatic})
	w.mu.Lock()
	w.typeOf[d] = t
	w.names[d] = name
	w.attrs[d] = &middle.CodegenFnAttrs{Flags: middle.AttrForeignItem, SymbolName: name, ImportLinkage: linkage}
	w.mu.Unlock()
	return d
}

// TestStaticsScalar: an immutable static read from a function and a
// `static mut` read and updated across calls.
//
//	p!("== scalar\n");
//	p!("%d %lld\n", greet(), COUNTER);
//	p!("%lld %lld %lld\n", bump(bb(5)), bump(bb(-50)), COUNTER);
func TestStaticsScalar(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	I32, I64 := ty.Types.I32, ty.Types.I64
	greeting := w.static("GREETING", I32, false, stBytes(42, 4, 4, false))
	counter := w.static("COUNTER", I64, true, stBytes(100, 8, 8, true))
	greet := w.fnDecl("greet", ty.AbiRust, I32)
	{
		s := w.scBody(printf, I32)
		g := stPlace(s, greeting, I32, false)
		s.assign(s.cur(), pl(0), use_(cp(g, deref)))
		s.finishRet(greet)
	}
	bump := w.fnDecl("bump", ty.AbiRust, I64, I64)
	{
		s := w.scBody(printf, I64, I64)
		c := stPlace(s, counter, I64, true)
		s.assign(s.cur(), pl(c, deref), binop(mir.BinAdd, cp(c, deref), cp(s.arg(0))))
		s.assign(s.cur(), pl(0), use_(cp(c, deref)))
		s.finishRet(bump)
	}
	main := w.cMain()
	s := w.scBody(printf, I32)
	c := stPlace(s, counter, I64, true)
	s.printf("== scalar\n")
	s.printf("%d %lld\n", s.callFn(greet, I32), cp(s.let(I64, use_(cp(c, deref)))))
	a := s.callFn(bump, I64, ci(I64, 5))
	b := s.callFn(bump, I64, ci(I64, -50))
	s.printf("%lld %lld %lld\n", a, b, cp(s.let(I64, use_(cp(c, deref)))))
	s.finishMain(main, 0)
	w.expect("== scalar\n42 100\n105 55 55\n", 0)
}

// stSectionOf returns the section name of symbol name in object obj.
func stSectionOf(t *testing.T, obj, name string) string {
	t.Helper()
	f, err := elf.Open(obj)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	syms, err := f.Symbols()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range syms {
		if s.Name == name {
			if int(s.Section) >= len(f.Sections) {
				t.Fatalf("symbol %s in special section %v", name, s.Section)
			}
			return f.Sections[s.Section].Name
		}
	}
	t.Fatalf("symbol %s not found in %s", name, obj)
	return ""
}

// stRun builds w, checks that each symbol of sects lives in a section
// whose name starts with the given prefix, runs the program and compares
// its output.
func stRun(t *testing.T, w *world, sects map[string]string, want string) {
	t.Helper()
	exe, res := w.build(Options{})
	for sym, prefix := range sects {
		found := false
		for _, o := range res.Objects {
			f, err := elf.Open(o)
			if err != nil {
				t.Fatal(err)
			}
			syms, _ := f.Symbols()
			f.Close()
			for _, s := range syms {
				if s.Name == sym {
					found = true
				}
			}
			if found {
				if sec := stSectionOf(t, o, sym); !strings.HasPrefix(sec, prefix) {
					t.Errorf("%s is in section %q, want %q", sym, sec, prefix)
				}
				break
			}
		}
		if !found {
			t.Errorf("symbol %s not found", sym)
		}
	}
	out, err := exec.Command(exe).Output()
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	expectLines(t, string(out), want)
}

// TestStaticsBss: a large zero-initialized `static mut` is emitted in
// .bss and is writable.
//
//	p!("== bss\n");
//	ZBUF[100] = 9;
//	p!("%llu %llu %llu\n", ZBUF[0], ZBUF[100], ZBUF[511]);
func TestStaticsBss(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	U64, Usize := ty.Types.U64, ty.Types.Usize
	bufT := ty.NewArrayUsize(U64, 512)
	zbuf := w.static("ZBUF", bufT, true, mir.NewAllocation(4096, 8, true, ty.Mut))
	main := w.cMain()
	s := w.scBody(printf, ty.Types.I32)
	z := stPlace(s, zbuf, bufT, true)
	idx := func(i int64) mir.Local { return s.let(Usize, use_(ci(Usize, i))) }
	i0, i100, i511 := idx(0), idx(100), idx(511)
	s.printf("== bss\n")
	s.assign(s.cur(), pl(z, deref, mir.IndexElem(i100)), use_(ci(U64, 9)))
	s.printf("%llu %llu %llu\n", cp(z, deref, mir.IndexElem(i0)), cp(z, deref, mir.IndexElem(i100)), cp(z, deref, mir.IndexElem(i511)))
	s.finishMain(main, 0)
	stRun(t, w, map[string]string{"ZBUF": ".bss"}, "== bss\n0 9 0\n")
}

// TestStaticsFnTable: a static array of fn pointers (relocations to
// functions) indexed at run time and called indirectly.
//
//	p!("== fntable\n");
//	for i in 0..3 { p!("%d\n", TABLE[bb(i)](10)); }
func TestStaticsFnTable(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	I32, Usize := ty.Types.I32, ty.Types.Usize
	var fns []base.DefId
	for i, op := range []struct {
		op mir.BinOp
		k  int64
	}{{mir.BinAdd, 1}, {mir.BinMul, 2}, {mir.BinSub, 3}} {
		f := w.fnDecl([]string{"f1", "f2", "f3"}[i], ty.AbiRust, I32, I32)
		s := w.scBody(printf, I32, I32)
		s.assign(s.cur(), pl(0), binop(op.op, cp(s.arg(0)), ci(I32, op.k)))
		s.finishRet(f)
		fns = append(fns, f)
	}
	fnT := ty.NewFnPtr(ty.NewFnSig([]*ty.Ty{I32}, I32, false, ty.Safe, ty.AbiRust))
	tabT := ty.NewArrayUsize(fnT, 3)
	a := mir.NewAllocation(24, 8, true, ty.Immut)
	for i, f := range fns {
		a.Provenance.InsertPtr(uint64(8*i), mir.ProvenanceOf(w.fnAlloc(f)))
	}
	table := w.static("TABLE", tabT, false, a)
	main := w.cMain()
	s := w.scBody(printf, I32)
	tl := stPlace(s, table, tabT, false)
	s.printf("== fntable\n")
	for i := range 3 {
		ix := s.let(Usize, use_(ci(Usize, int64(i))))
		fp := s.let(fnT, use_(cp(tl, deref, mir.IndexElem(ix))))
		s.printf("%d\n", s.callOp(cp(fp), I32, ci(I32, 10)))
	}
	s.finishMain(main, 0)
	w.expect("== fntable\n11\n20\n7\n", 0)
}

// TestStaticsStrArray: a static array of &str (relocations to string
// data plus lengths) printed with %.*s.
//
//	p!("== strarray\n");
//	for i in 0..3 { let s = NAMES[bb(i)]; p!("[%.*s]\n", s.len() as i32, s.as_ptr()); }
func TestStaticsStrArray(t *testing.T) {
	w := newWorld(t)
	scSizedLang(w)
	printf := w.printfDecl()
	I32, Usize, U8 := ty.Types.I32, ty.Types.Usize, ty.Types.U8
	strRef := ty.NewImmRef(ty.Types.Str)
	arrT := ty.NewArrayUsize(strRef, 3)
	a := mir.NewAllocation(48, 8, true, ty.Immut)
	for i, n := range []string{"alpha", "be", "gamma!"} {
		a.Provenance.InsertPtr(uint64(16*i), mir.ProvenanceOf(w.memAlloc([]byte(n), 1)))
		putU64(a.Bytes[16*i+8:], uint64(len(n)))
	}
	names := w.static("NAMES", arrT, false, a)
	main := w.cMain()
	s := w.scBody(printf, I32)
	nl := stPlace(s, names, arrT, false)
	s.printf("== strarray\n")
	for i := range 3 {
		ix := s.let(Usize, use_(ci(Usize, int64(i))))
		sl := s.let(strRef, use_(cp(nl, deref, mir.IndexElem(ix))))
		raw := s.let(ty.NewImmPtr(ty.Types.Str), &mir.RawPtr{Kind: mir.RawPtrConst, Place: pl(sl, deref)})
		p := s.cast(mir.CastPtrToPtr, cp(raw), ty.NewImmPtr(U8))
		n := s.cast(mir.CastIntToInt, s.un(mir.UnPtrMetadata, Usize, cp(sl)), I32)
		s.printf("[%.*s]\n", n, p)
	}
	s.finishMain(main, 0)
	w.expect("== strarray\n[alpha]\n[be]\n[gamma!]\n", 0)
}

// TestStaticsNested: a static holding a reference to another static.
//
//	p!("== nested\n");
//	p!("%u %d\n", *PTR, (PTR as *const u32 == &raw const INNER) as i32);
func TestStaticsNested(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	U32, I32, Bool := ty.Types.U32, ty.Types.I32, ty.Types.Bool
	inner := w.static("INNER", U32, false, stBytes(7, 4, 4, false))
	a := mir.NewAllocation(8, 8, true, ty.Immut)
	a.Provenance.InsertPtr(0, mir.ProvenanceOf(w.allocMap().ReserveAndSetStaticAlloc(inner)))
	refT := ty.NewImmRef(U32)
	ptr := w.static("PTR", refT, false, a)
	main := w.cMain()
	s := w.scBody(printf, I32)
	pp := stPlace(s, ptr, refT, false)
	r := s.let(refT, use_(cp(pp, deref)))
	il := stPlace(s, inner, U32, false)
	ip := s.let(ty.NewImmPtr(U32), &mir.RawPtr{Kind: mir.RawPtrConst, Place: pl(il, deref)})
	rp := s.cast(mir.CastPtrToPtr, cp(r), ty.NewImmPtr(U32))
	s.printf("== nested\n")
	s.printf("%u %d\n", cp(r, deref), s.cast(mir.CastIntToInt, s.bin(mir.BinEq, Bool, rp, cp(ip)), I32))
	s.finishMain(main, 0)
	w.expect("== nested\n7 1\n", 0)
}

// TestStaticsLinkSection: a `#[link_section]` static mut lands in its
// section (checked in the object and through the linker's
// __start_/__stop_ symbols) and is writable.
//
//	p!("== section\n");
//	SECT += 1;
//	p!("%x %d\n", SECT, (&raw const __stop_rs_sect).offset_from(&raw const __start_rs_sect) as i32);
func TestStaticsLinkSection(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	U32, U8, I32, Usize := ty.Types.U32, ty.Types.U8, ty.Types.I32, ty.Types.Usize
	sect := w.static("SECT", U32, true, stBytes(0xabcd, 4, 4, true))
	w.setAttrs(sect, &middle.CodegenFnAttrs{LinkSection: "rs_sect"})
	start := stForeign(w, "__start_rs_sect", U8, middle.LinkageNone)
	stop := stForeign(w, "__stop_rs_sect", U8, middle.LinkageNone)
	main := w.cMain()
	s := w.scBody(printf, I32)
	sl := stPlace(s, sect, U32, true)
	addr := func(d base.DefId) mir.Operand {
		l := stPlace(s, d, U8, false)
		p := s.let(ty.NewImmPtr(U8), &mir.RawPtr{Kind: mir.RawPtrConst, Place: pl(l, deref)})
		return s.cast(mir.CastPointerExposeProvenance, cp(p), Usize)
	}
	s.printf("== section\n")
	s.assign(s.cur(), pl(sl, deref), binop(mir.BinAdd, cp(sl, deref), ci(U32, 1)))
	n := s.cast(mir.CastIntToInt, s.bin(mir.BinSub, Usize, addr(stop), addr(start)), I32)
	s.printf("%x %d\n", cp(s.let(U32, use_(cp(sl, deref)))), n)
	s.finishMain(main, 0)
	stRun(t, w, map[string]string{"SECT": "rs_sect"}, "== section\nabce 4\n")
}

// TestStaticsForeign: an extern static defined by a C helper, read before
// and after C modifies it.
//
//	p!("== foreign\n");
//	p!("%d\n", c_ext_static);
//	c_bump_static(bb(6));
//	p!("%d\n", c_ext_static);
func TestStaticsForeign(t *testing.T) {
	w := newWorld(t)
	ciCompile(t, w, stC)
	printf := w.printfDecl()
	I32 := ty.Types.I32
	ext := stForeign(w, "c_ext_static", I32, middle.LinkageNone)
	bump := w.foreignFn("c_bump_static", false, ty.Types.Unit, I32)
	main := w.cMain()
	s := w.scBody(printf, I32)
	s.printf("== foreign\n")
	e := stPlace(s, ext, I32, false)
	s.printf("%d\n", cp(s.let(I32, use_(cp(e, deref)))))
	s.callFn(bump, ty.Types.Unit, ci(I32, 6))
	e2 := stPlace(s, ext, I32, false)
	s.printf("%d\n", cp(s.let(I32, use_(cp(e2, deref)))))
	s.finishMain(main, 0)
	w.expect("== foreign\n1234\n1240\n", 0)
}

// TestStaticsExternWeak: an `#[linkage = "extern_weak"]` foreign static
// whose symbol is not defined anywhere reads as a null pointer.
//
//	p!("== weak\n");
//	p!("%d\n", missing_weak.is_null() as i32);
func TestStaticsExternWeak(t *testing.T) {
	w := newWorld(t)
	printf := w.printfDecl()
	I32, Bool := ty.Types.I32, ty.Types.Bool
	pT := ty.NewImmPtr(ty.Types.U8)
	weak := stForeign(w, "missing_weak", pT, middle.LinkageExternalWeak)
	main := w.cMain()
	s := w.scBody(printf, I32)
	s.printf("== weak\n")
	wl := stPlace(s, weak, pT, false)
	v := s.let(pT, use_(cp(wl, deref)))
	null := mir.ConstFromScalar(pT, mir.NullPtr, base.Span{})
	s.printf("%d\n", s.cast(mir.CastIntToInt, s.bin(mir.BinEq, Bool, cp(v), null), I32))
	s.finishMain(main, 0)
	w.expect("== weak\n1\n", 0)
}
