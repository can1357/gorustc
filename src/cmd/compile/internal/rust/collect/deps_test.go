package collect

import (
	"os"
	"path/filepath"
	"testing"

	"cmd/compile/internal/rust/middle"
)

// TestDepsRecording checks the HIR accessors record signature and body
// reads (middle/deps.go) and that the impl-set fingerprint is stable and
// sensitive to the impls of the trait.
func TestDepsRecording(t *testing.T) {
	prelude, err := os.ReadFile(filepath.Join("testdata", "collect", "prelude.rs"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(prelude) + `
pub trait Show {}
pub struct A;
impl Show for A {}
pub fn f(x: u8) -> u8 {
    x
}
`
	p := newRsProg(t, src)
	tcx := p.tcx
	tcx.EnableDeps()
	f, _ := p.defByPath("f")
	has := func(s middle.DepSet, k middle.DepKind) bool {
		for _, in := range s.Inputs() {
			if in.Kind == k && in.Key == tcx.DefPathHash(f) {
				return true
			}
		}
		return false
	}
	var sigSet, bodySet middle.DepSet
	w := tcx.Fork()
	sigSet = w.Recording(func() { w.HirOwnerNode(f) })
	bid, _ := w.HirBodyIdOf(f)
	bodySet = w.Recording(func() { w.HirBody(bid) })
	if !has(sigSet, middle.DepOwnerSig) || has(sigSet, middle.DepOwnerBody) {
		t.Errorf("owner node read: inputs %v", sigSet.Inputs())
	}
	if !has(bodySet, middle.DepOwnerBody) {
		t.Errorf("body read: inputs %v", bodySet.Inputs())
	}

	show, _ := p.defByPath("Show")
	fp1 := tcx.Fork()
	a := implSetFingerprint(fp1, middle.ImplSetKey{Trait: show, Crate: 0})
	b := implSetFingerprint(newRsProg(t, src).tcx, middle.ImplSetKey{Trait: show, Crate: 0})
	if a != b {
		t.Errorf("impl set fingerprint differs across sessions: %v vs %v", a, b)
	}
	q := newRsProg(t, src+"pub struct B;\nimpl Show for B {}\n")
	show2, _ := q.defByPath("Show")
	if c := implSetFingerprint(q.tcx, middle.ImplSetKey{Trait: show2, Crate: 0}); c == a {
		t.Error("impl set fingerprint unchanged by a new impl")
	}
}
