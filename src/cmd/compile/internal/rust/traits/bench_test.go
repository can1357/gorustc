package traits

import (
	"fmt"
	"strings"
	"testing"

	"cmd/compile/internal/rust/infer"
)

// clone200 is `Vec<String>: Clone`-like: a trait with 200 candidate impls
// for distinct types plus a blanket-ish impl for Vec<T>.
func clone200() string {
	var b strings.Builder
	b.WriteString("trait Cl {}\nstruct Vec<T>(*const T);\nstruct String;\nimpl Cl for String {}\nimpl<T: Cl> Cl for Vec<T> {}\n")
	for i := range 200 {
		fmt.Fprintf(&b, "struct S%d<T>(T);\nimpl<T: Cl> Cl for S%d<T> {}\n", i, i)
	}
	return b.String()
}

func benchSelect(b *testing.B, w *world) {
	env, sc := w.env("")
	pred := w.parsePred(sc, "Vec<String>: Cl")
	infcx := w.newInfcx(typeckMode)
	ocx := NewObligationCtxt(infcx)
	ocx.RegisterObligation(infer.NewObligation(infer.DummyCause(), env, pred))
	if errs := ocx.EvaluateObligationsErrorOnAmbiguity(); len(errs) != 0 {
		b.Fatalf("Vec<String>: Cl failed")
	}
}

// BenchmarkSelect200Impls solves `Vec<String>: Cl` with a fresh inference
// context per iteration; the per-compilation global caches are warm, as for
// every obligation after the first in a crate.
func BenchmarkSelect200Impls(b *testing.B) {
	w := newWorld(b, clone200())
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		benchSelect(b, w)
	}
}

const iter5 = `
trait Iter { type Item; }
struct VecIntoIter<T>(*const T);
struct Map<I, F>(I, F);
struct Filter<I, P>(I, P);
struct Rev<I>(I);
struct Enumerate<I>(I);
struct Take<I>(I);
impl<T> Iter for VecIntoIter<T> { type Item = T; }
impl<B, I: Iter, F: FnMut(<I as Iter>::Item) -> B> Iter for Map<I, F> { type Item = B; }
impl<I: Iter, P: FnMut(&<I as Iter>::Item) -> bool> Iter for Filter<I, P> { type Item = <I as Iter>::Item; }
impl<I: Iter> Iter for Rev<I> { type Item = <I as Iter>::Item; }
impl<I: Iter> Iter for Enumerate<I> { type Item = (usize, <I as Iter>::Item); }
impl<I: Iter> Iter for Take<I> { type Item = <I as Iter>::Item; }
fn to_u16(x: (usize, u8)) -> u16;
fn keep(x: &(usize, u8)) -> bool;
`

// BenchmarkNormalize5DeepIterator normalizes the item type of a 5-deep
// iterator adaptor chain (Map<Filter<Rev<Enumerate<Take<..>>>>>) whose
// impls carry Fn* bounds on fn items, with a fresh inference context per
// iteration and all nested obligations solved.
func BenchmarkNormalize5DeepIterator(b *testing.B) {
	w := newWorld(b, iter5)
	const src = "<Map<Filter<Rev<Enumerate<Take<VecIntoIter<u8>>>>, keep>, to_u16> as Iter>::Item"
	if got := w.normalize(typeckMode, "", src); !w.sameTy("", got, "u16") {
		b.Fatalf("normalized to %v", got)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		w.normalize(typeckMode, "", src)
	}
}

// BenchmarkEvalCacheHitFastPath measures the fast path on a warm global
// evaluation cache: `Vec<String>: Cl` decided at registration.
func BenchmarkEvalCacheHitFastPath(b *testing.B) {
	w := newWorld(b, clone200())
	benchSelect(b, w)
	env, sc := w.env("")
	pred := w.parsePred(sc, "Vec<String>: Cl")
	infcx := w.newInfcx(typeckMode)
	o := infer.NewObligation(infer.DummyCause(), env, pred)
	if !EvaluateObligationNoOverflow(infcx, o).MustApply() {
		b.Fatal("Vec<String>: Cl does not hold")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, ok := fastHolds(infcx, &o); !ok {
			b.Fatal("fast path missed")
		}
	}
}

// BenchmarkEvaluateCached measures EvaluateObligation of a goal whose
// answer is in the global evaluation cache.
func BenchmarkEvaluateCached(b *testing.B) {
	w := newWorld(b, clone200())
	env, sc := w.env("")
	pred := w.parsePred(sc, "Vec<String>: Cl")
	infcx := w.newInfcx(typeckMode)
	o := infer.NewObligation(infer.DummyCause(), env, pred)
	EvaluateObligationNoOverflow(infcx, o)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		EvaluateObligationNoOverflow(infcx, o)
	}
}
