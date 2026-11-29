package mangle

import (
	"strings"
	"testing"

	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
)

// artifactProgram describes core and alloc items and a root crate named
// root; rootFirst numbers the root crate before the sysroot crates.
func artifactProgram(root string, rootFirst bool) string {
	crates := "crate core\ncrate alloc\ncrate " + root + " local\n"
	if rootFirst {
		crates = "crate " + root + " local\ncrate alloc\ncrate core\n"
	}
	return crates + strings.ReplaceAll(`
trait core::clone::Clone
fn core::clone::Clone::clone
fn core::ptr::drop_glue<T>
struct alloc::alloc::Global;
struct alloc::vec::Vec<T, A = alloc::alloc::Global>
impl alloc::vec::{impl#0}<T> = alloc::vec::Vec<T>
fn alloc::vec::{impl#0}::push
fn alloc::vec::{impl#0}::new @inline
closure alloc::vec::{impl#0}::push::{closure#0}
fn alloc::fmt::format @inline
closure alloc::fmt::format::{closure#0}
fn alloc::rt::start<T> @inline_never
fn alloc::alloc::handle_alloc_error
struct ROOT::Local;
fn ROOT::main
inst alloc::vec::{impl#0}::push<u8>
inst alloc::vec::{impl#0}::new<u8>
inst alloc::vec::{impl#0}::push::{closure#0}<u8>
inst alloc::vec::{impl#0}::push<alloc::vec::Vec<(u8, u16)>>
inst drop core::ptr::drop_glue<alloc::vec::Vec<u8>>
inst clone core::clone::Clone::clone<(u8, u16)>
inst alloc::fmt::format
inst alloc::fmt::format::{closure#0}
inst alloc::rt::start<()>
inst alloc::alloc::handle_alloc_error
inst alloc::vec::{impl#0}::push<ROOT::Local>
inst ROOT::main
`, "ROOT", root)
}

// TestArtifactIndependence checks that an instance whose identity mentions
// only upstream crates gets the same symbol in two artifacts that differ
// in root crate, crate numbering, crate type and opt-level, although
// rustc's rule (instantiating crate = root) gives different ones.
func TestArtifactIndependence(t *testing.T) {
	ids := map[string]uint64{"core": 0x1111, "alloc": 0x2222, "app_one": 0x3333, "app_two": 0x4444}
	build := func(root string, rootFirst bool, opts session.Options) *harness {
		h := newHarness()
		h.opts = opts
		if err := h.parse(artifactProgram(root, rootFirst), ids); err != nil {
			t.Fatal(err)
		}
		middle.SymbolNameQuery.ProvideFor(h.tcx, symbolNameProvider)
		return h
	}
	a := build("app_one", false, session.Options{Kind: session.CrateBin, OptLevel: 0})
	b := build("app_two", true, session.Options{Kind: session.CrateCdylib, OptLevel: 3})
	if len(a.insts) != len(b.insts) {
		t.Fatal("instance lists differ")
	}
	shared := 0
	for i := range a.insts {
		ca, cb := a.insts[i], b.insts[i]
		sa, sb := a.tcx.SymbolName(ca.inst), b.tcx.SymbolName(cb.inst)
		ra, rb := SymbolNameForInstanceInCrate(a.tcx, ca.inst, a.local), SymbolNameForInstanceInCrate(b.tcx, cb.inst, b.local)
		checkWholeProgram(t, ca.src, sa, ra)
		checkWholeProgram(t, cb.src, sb, rb)
		if strings.Contains(ca.src, "app_one") {
			if sa == sb {
				t.Errorf("%s: same symbol %s in both artifacts", ca.src, sa)
			}
			continue
		}
		if sa != sb {
			t.Errorf("%s: %s in one artifact, %s in the other", ca.src, sa, sb)
		}
		if ra != sa && ra == rb {
			t.Errorf("%s: rustc's rule gives the same symbol %s in both artifacts", ca.src, ra)
		}
		shared++
	}
	if shared < 8 {
		t.Errorf("only %d shared instances", shared)
	}
	t.Logf("%d instances shared between artifacts", shared)
}
