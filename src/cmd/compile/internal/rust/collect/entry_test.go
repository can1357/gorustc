package collect

import (
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/session"
)

func binCrate(name, attrs string) attrsCrate {
	return attrsCrate{name: name, types: []session.CrateType{session.CrateBin}, attrs: attrs,
		features: []string{"rustc_attrs"}}
}

// setMain records what the resolver's main_def found for crate 0.
func (p *attrsProg) setMain(d base.DefId) {
	p.mainRes[0] = hir.Res{Kind: hir.ResDef, Def: hir.DefKind{Tag: p.tcx.DefKind(d)}, DefId: d}
}

// TestEntryFnProbes mirrors testdata/attrs/ent_*.rs; entry.out records
// which function each rustc-compiled probe ran.
func TestEntryFnProbes(t *testing.T) {
	out := map[string]string{}
	for _, l := range attrsReadOut(t, "entry.out") {
		k, v, _ := strings.Cut(l, ": ")
		out[k] = v
	}

	// ent_rustc_main.rs: #[rustc_main] wins over fn main.
	p := newAttrsProg(t, binCrate("ent_rustc_main", ""))
	other := p.def(p.root(0), base.DefFn, "other", `#[rustc_main]`)
	p.setMain(p.def(p.root(0), base.DefFn, "main", ``))
	if d, ok := EntryFn(p.tcx); !ok || d != other || out["ent_rustc_main"] != "rustc_main" {
		t.Errorf("rustc_main: %v %v (rustc ran %q)", d, ok, out["ent_rustc_main"])
	}

	// ent_use.rs: mod m { pub fn main() } use m::main;
	// ent_nested.rs: use m::{other, main};
	for _, probe := range []struct{ name, want string }{{"ent_use", "imported main"}, {"ent_nested", "nested main"}} {
		p = newAttrsProg(t, binCrate(probe.name, ""))
		m := p.def(p.root(0), base.DefMod, "m", ``)
		mmain := p.def(m, base.DefFn, "main", ``)
		p.setMain(mmain)
		if d, ok := EntryFn(p.tcx); !ok || d != mmain || out[probe.name] != probe.want {
			t.Errorf("%s: %v %v (rustc ran %q)", probe.name, d, ok, out[probe.name])
		}
	}
}

func TestEntryFnRules(t *testing.T) {
	// main_def is a fn item of the root, or one imported (single or glob,
	// local or from another crate): it is the entry.
	p := newAttrsProg(t, binCrate("a", ""))
	main := p.def(p.root(0), base.DefFn, "main", ``)
	p.setMain(main)
	if d, ok := EntryFn(p.tcx); !ok || d != main {
		t.Errorf("fn main: %v %v", d, ok)
	}

	// #[rustc_main] on a fn anywhere in the crate wins (the --test harness);
	// on a non-fn it is ignored.
	p = newAttrsProg(t, binCrate("a", ""))
	p.setMain(p.def(p.root(0), base.DefFn, "main", ``))
	m := p.def(p.root(0), base.DefMod, "m", `#[rustc_main]`)
	tm := p.def(m, base.DefFn, "test_main", `#[rustc_main]`)
	if d, ok := EntryFn(p.tcx); !ok || d != tm {
		t.Errorf("nested rustc_main: %v %v", d, ok)
	}

	// `main` does not resolve at the root (only in a submodule or a fn
	// body): no entry point.
	p = newAttrsProg(t, binCrate("a", ""))
	m = p.def(p.root(0), base.DefMod, "m", ``)
	p.def(m, base.DefFn, "main", ``)
	if _, ok := EntryFn(p.tcx); ok {
		t.Error("unresolved main accepted")
	}

	// `main` resolves to something that is not a fn.
	p = newAttrsProg(t, binCrate("a", ""))
	p.setMain(p.def(p.root(0), base.DefStatic, "main", ``))
	if _, ok := EntryFn(p.tcx); ok {
		t.Error("static main accepted")
	}

	// Libraries and #![no_main] crates have none.
	p = newAttrsProg(t, attrsCrate{name: "lib", types: []session.CrateType{session.CrateRlib}})
	p.setMain(p.def(p.root(0), base.DefFn, "main", ``))
	if _, ok := EntryFn(p.tcx); ok {
		t.Error("lib crate entry")
	}
	p = newAttrsProg(t, binCrate("nm", `#![no_main]`))
	p.setMain(p.def(p.root(0), base.DefFn, "main", ``))
	if _, ok := EntryFn(p.tcx); ok {
		t.Error("no_main crate entry")
	}
}
