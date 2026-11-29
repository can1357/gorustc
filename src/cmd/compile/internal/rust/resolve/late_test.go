package resolve

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/lower"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
)

// Tests of late resolution. Each testdata/late/*.rs file is one program
// rustc accepts. Directives:
//
//	//@ edition: 2018          (default 2021)
//	//@ std                    (default: a `#![no_core]` crate checked alone)
//	//@ run: TEXT              (std programs: rustc's run prints TEXT; the
//	                            printed values justify the expectations)
//
// A line `//~ @TEXT+N: WANT` names the node starting N bytes into the first
// occurrence of TEXT outside comments (for places a marker cannot go, such
// as format strings).
//
// A marker comment /*@NAME*/ directly before a token names the node that
// starts there; a line `//~ NAME: WANT` states its resolution: a def path
// (`main::m::f`), `local@B` (the binding marked B), `prim u8`,
// `SelfTyAlias PATH`, `SelfTyParam PATH`, `SelfCtor PATH`, `err`, with
// ` +N` for N segments left to type checking; `label@L` for a break or
// continue whose target is marked L; `impl PATH` for an impl item's trait
// item; `traits P1, P2` for the traits in scope at a method call;
// `synth legacy` / `synth patharg` for the anon const created for a legacy
// const generic argument / a const argument written as a type path.

var (
	markerRe = regexp.MustCompile(`/\*@([A-Za-z0-9_]+)\*/`)
	expectRe = regexp.MustCompile(`(?m)^\s*//~ ([A-Za-z0-9_]+|@[^:]+\+[0-9]+): (.*)$`)
)

func tcDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu")
}

// lateSession runs the eager phase on src. A non-std program becomes a
// one-crate graph (no sysroot).
func lateSession(t testing.TB, src, edition string, std bool) (*middle.Ctxt, *Resolver, *base.SourceFile) {
	return lateSessionFile(t, "main.rs", src, edition, std)
}

// lateSessionFile is lateSession with the root file at relative path rel
// (rustc's file!() and panic locations print the path as given).
func lateSessionFile(t testing.TB, rel, src, edition string, std bool) (*middle.Ctxt, *Resolver, *base.SourceFile) {
	t.Helper()
	dir := t.TempDir()
	if d := filepath.Dir(rel); d != "." {
		os.MkdirAll(filepath.Join(dir, d), 0o755)
	}
	writeFile(t, dir, rel, src)
	f := rel
	typ := "bin"
	if !std {
		typ = "lib"
	}
	sess, err := driver.NewSession([]string{"--edition=" + edition, "--crate-type", typ, f}, os.Environ(), dir)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if !std {
		root := sess.Graph.Crate(sess.Graph.Root)
		root.Num = 0
		root.Externs = nil
		sess.Graph = &session.Graph{Crates: []*session.Crate{root}, Root: 0}
	}
	tcx := middle.New(sess)
	if _, err := RunEager(tcx); err != nil {
		t.Fatalf("eager phase: %v", err)
	}
	r := ForCrate(tcx, sess.Graph.Root)
	sf := sess.Sources.File(r.GraphRoot.Span.Lo)
	return tcx, r, sf
}

// allOwners lists the owners of r's crate in DefIndex order.
func allOwners(r *Resolver) []base.DefId { return r.OwnerDefs() }

// lateResults are the merged results of all owners of a crate.
type lateResults struct {
	r       *Resolver
	partial map[syntax.NodeId]lower.PartialRes
	labels  map[syntax.NodeId]syntax.NodeId
	traits  map[syntax.NodeId][]hir.TraitCandidate
}

// lateResolveAll resolves every owner and merges the results.
func lateResolveAll(t testing.TB, tcx *middle.Ctxt, r *Resolver) *lateResults {
	all := &lateResults{r: r, partial: map[syntax.NodeId]lower.PartialRes{}, labels: map[syntax.NodeId]syntax.NodeId{},
		traits: map[syntax.NodeId][]hir.TraitCandidate{}}
	for _, d := range allOwners(r) {
		var o *lateOwner
		func() {
			defer func() {
				if x := recover(); x != nil {
					if ice, ok := x.(*base.ICE); ok {
						loc := ""
						if !ice.Span.IsDummy() {
							loc = " at " + tcx.Sess().Sources.Loc(ice.Span)
						}
						t.Fatalf("owner %s: %s%s", tcx.DefPathDebugStr(d), ice.Msg, loc)
					}
					panic(x)
				}
			}()
			o = r.lateOwner(tcx, d)
		}()
		for i := range o.partial {
			all.partial[o.partial[i].id] = o.partial[i].decode(o.rare)
		}
		for _, rec := range o.labels {
			all.labels[rec.id] = rec.target
		}
		for _, rec := range o.traits {
			all.traits[rec.id] = rec.traits
		}
	}
	return all
}

// nodeIndex maps source positions to the nodes starting there.
type nodeIndex struct {
	syntax.DefaultVisitor
	byPos   map[base.Pos][]syntax.NodeId
	targets map[base.Pos][]syntax.NodeId // loops and labeled blocks
}

func (n *nodeIndex) add(sp base.Span, id syntax.NodeId) { n.byPos[sp.Lo] = append(n.byPos[sp.Lo], id) }

func (n *nodeIndex) VisitPat(v syntax.Visitor, p *syntax.Pat) {
	n.add(p.Span, p.ID)
	// A pattern made of a `$name` metavariable has the metavariable's span;
	// the identifier keeps the caller's.
	if id, ok := p.Kind.(*syntax.PatIdent); ok && id.Ident.Span.Lo != p.Span.Lo {
		n.add(id.Ident.Span, p.ID)
	}
	syntax.WalkPat(v, p)
}

func (n *nodeIndex) VisitExpr(v syntax.Visitor, e *syntax.Expr) {
	n.add(e.Span, e.ID)
	switch k := e.Kind.(type) {
	case *syntax.ExprLoop, *syntax.ExprWhile, *syntax.ForLoop:
		n.targets[e.Span.Lo] = append(n.targets[e.Span.Lo], e.ID)
	case *syntax.ExprBlock:
		if k.Label != nil {
			n.targets[e.Span.Lo] = append(n.targets[e.Span.Lo], k.Block.ID)
		}
	}
	syntax.WalkExpr(v, e)
}

func (n *nodeIndex) VisitTy(v syntax.Visitor, t *syntax.Ty) {
	n.add(t.Span, t.ID)
	syntax.WalkTy(v, t)
}

func (n *nodeIndex) VisitGenericParam(v syntax.Visitor, p *syntax.GenericParam) {
	n.add(p.Ident.Span, p.ID)
	syntax.WalkGenericParam(v, p)
}

func (n *nodeIndex) VisitPathSegment(v syntax.Visitor, s *syntax.PathSegment) {
	if s.ID != syntax.DummyNodeId {
		n.add(s.Ident.Span, s.ID)
	}
	syntax.WalkPathSegment(v, s)
}

func (n *nodeIndex) VisitAssocItem(v syntax.Visitor, it *syntax.AssocItem, c syntax.AssocCtxt) {
	n.add(it.Span, it.ID)
	syntax.WalkAssocItem(v, it, c)
}

func (n *nodeIndex) VisitPolyTraitRef(v syntax.Visitor, p *syntax.PolyTraitRef) {
	n.add(p.TraitRef.Path.Span, p.TraitRef.RefID)
	syntax.WalkPolyTraitRef(v, p)
}

func (n *nodeIndex) VisitAttribute(syntax.Visitor, *syntax.Attribute) {}

type lateExpect struct {
	name, want string
	pos        base.Pos
}

// resString renders a resolution for comparison with expectations.
func resString(tcx *middle.Ctxt, pr lower.PartialRes, names map[syntax.NodeId]string) string {
	r := pr.Base.R
	var s string
	switch r.Kind {
	case hir.ResDef:
		s = tcx.DefPathDebugStr(r.DefId)
	case hir.ResLocal:
		if n, ok := names[pr.Base.Binding]; ok {
			s = "local@" + n
		} else {
			s = fmt.Sprintf("local#%d", pr.Base.Binding)
		}
	case hir.ResPrimTy:
		s = "prim " + r.Prim.Name()
	case hir.ResSelfTyAlias:
		s = "SelfTyAlias " + tcx.DefPathDebugStr(r.DefId)
	case hir.ResSelfTyParam:
		s = "SelfTyParam " + tcx.DefPathDebugStr(r.DefId)
	case hir.ResSelfCtor:
		s = "SelfCtor " + tcx.DefPathDebugStr(r.DefId)
	case hir.ResErr:
		s = "err"
	default:
		s = r.String()
	}
	if pr.UnresolvedSegments != 0 {
		s += fmt.Sprintf(" +%d", pr.UnresolvedSegments)
	}
	return s
}

// checkLateFile runs the expectations of one test program.
func checkLateFile(t *testing.T, path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	src := string(data)
	edition := "2021"
	if m := regexp.MustCompile(`(?m)^//@ edition: (\d+)`).FindStringSubmatch(src); m != nil {
		edition = m[1]
	}
	std := regexp.MustCompile(`(?m)^//@ std\s*$`).MatchString(src)
	checkWithRustc(t, path, src, edition, std)

	tcx, r, sf := lateSession(t, src, edition, std)
	all := lateResolveAll(t, tcx, r)

	idx := &nodeIndex{byPos: map[base.Pos][]syntax.NodeId{}, targets: map[base.Pos][]syntax.NodeId{}}
	syntax.WalkCrate(idx, r.AST)

	markers := map[string]base.Pos{}
	for _, m := range markerRe.FindAllStringSubmatchIndex(src, -1) {
		markers[src[m[2]:m[3]]] = sf.Start + base.Pos(m[1])
	}
	// Names of bindings for local@ rendering.
	names := map[syntax.NodeId]string{}
	for name, pos := range markers {
		for _, id := range idx.byPos[pos] {
			if pr, ok := all.partial[id]; ok && pr.Base.R.Kind == hir.ResLocal && pr.Base.Binding == id {
				names[id] = name
			}
		}
	}
	exps := expectRe.FindAllStringSubmatch(src, -1)
	if len(exps) == 0 {
		t.Fatalf("no expectations")
	}
	for _, e := range exps {
		name, want := e[1], strings.TrimSpace(e[2])
		pos, ok := markers[name]
		if strings.HasPrefix(name, "@") {
			pos, ok = textPos(src, sf, name[1:])
		}
		if !ok {
			t.Errorf("%s: no marker", name)
			continue
		}
		got := lateLookup(tcx, all, idx, markers, names, pos, want)
		if got != want {
			t.Errorf("%s: got %q, want %q", name, got, want)
		}
	}
}

// textPos locates `TEXT+N`: N bytes into the first occurrence of TEXT on
// a line that is not a comment.
func textPos(src string, sf *base.SourceFile, spec string) (base.Pos, bool) {
	i := strings.LastIndex(spec, "+")
	text := spec[:i]
	n := 0
	fmt.Sscan(spec[i+1:], &n)
	off := 0
	for _, line := range strings.SplitAfter(src, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "//") {
			if j := strings.Index(line, text); j >= 0 {
				return sf.Start + base.Pos(off+j+n), true
			}
		}
		off += len(line)
	}
	return 0, false
}

// lateLookup renders what the node at pos resolved to, in the form of want.
func lateLookup(tcx *middle.Ctxt, all *lateResults, idx *nodeIndex, markers map[string]base.Pos, names map[syntax.NodeId]string,
	pos base.Pos, want string) string {
	ids := idx.byPos[pos]
	switch {
	case strings.HasPrefix(want, "label@"):
		for _, id := range ids {
			if tgt, ok := all.labels[id]; ok {
				tpos, ok := markers[strings.TrimPrefix(want, "label@")]
				if ok {
					for _, c := range idx.targets[tpos] {
						if c == tgt {
							return want
						}
					}
				}
				return fmt.Sprintf("label#%d", tgt)
			}
		}
		return "no label resolution"
	case strings.HasPrefix(want, "traits"):
		for _, id := range ids {
			if ts, ok := all.traits[id]; ok {
				var s []string
				for _, c := range ts {
					s = append(s, tcx.DefPathDebugStr(c.DefId))
				}
				return strings.TrimSpace("traits " + strings.Join(s, ", "))
			}
		}
		return "no traits"
	case strings.HasPrefix(want, "synth "):
		kind := map[string]lower.SyntheticConst{"legacy": lower.SyntheticLegacyConstArg, "patharg": lower.SyntheticConstPathArg}[strings.TrimPrefix(want, "synth ")]
		for _, id := range ids {
			if d, ok := all.r.LookupSyntheticConst(uint8(kind), id); ok {
				if tcx.DefKind(d) == base.DefAnonConst {
					return want
				}
			}
		}
		return "no synthetic const"
	case strings.HasPrefix(want, "impl "):
		for _, id := range ids {
			if pr, ok := all.partial[id]; ok {
				return "impl " + resString(tcx, pr, names)
			}
		}
		return "no impl resolution"
	}
	var got []string
	for _, id := range ids {
		if pr, ok := all.partial[id]; ok {
			s := resString(tcx, pr, names)
			if s == want {
				return s
			}
			got = append(got, s)
		}
	}
	if len(got) == 0 {
		return "no resolution"
	}
	return strings.Join(got, " | ")
}

// checkWithRustc verifies that rustc accepts the program and, with a
// `//@ run:` directive, prints the stated text.
func checkWithRustc(t *testing.T, path, src, edition string, std bool) {
	rustc := filepath.Join(tcDir(), "bin/rustc")
	if _, err := os.Stat(rustc); err != nil {
		return
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "prog")
	args := []string{"--edition=" + edition, "-o", out, path}
	if !std {
		args = append(args, "--crate-type=lib", "--emit=metadata")
	}
	if o, err := exec.Command(rustc, args...).CombinedOutput(); err != nil {
		t.Fatalf("rustc rejects the program: %v\n%s", err, o)
	}
	m := regexp.MustCompile(`(?m)^//@ run: (.*)$`).FindStringSubmatch(src)
	if m == nil || !std {
		return
	}
	o, err := exec.Command(out).Output()
	if err != nil {
		t.Fatalf("running: %v", err)
	}
	if got := strings.TrimSpace(string(o)); got != strings.TrimSpace(m[1]) {
		t.Fatalf("rustc's program prints %q, test states %q", got, m[1])
	}
}

func TestLateResolution(t *testing.T) {
	files, _ := filepath.Glob("testdata/late/*.rs")
	if len(files) == 0 {
		t.Fatal("no test programs")
	}
	for _, f := range files {
		t.Run(strings.TrimSuffix(filepath.Base(f), ".rs"), func(t *testing.T) {
			t.Parallel()
			checkLateFile(t, f)
		})
	}
}

// TestImplSelfTyHeadRes checks the header-only self type resolution of
// impls against the full late resolution of the same impls.
func TestImplSelfTyHeadRes(t *testing.T) {
	src := `
mod m { pub struct S<T>(pub T); pub trait Tr {} }
use m::S;
type A = S<u8>;
struct P<T>(T);
impl<T> S<T> {}
impl m::Tr for A {}
impl<U> m::Tr for P<U> {}
impl m::Tr for <u8 as Id>::Out {}
trait Id { type Out; }
impl Id for u8 { type Out = u8; }
impl m::Tr for (u8, u16) {}
fn f() { struct L; impl L {} }
fn main() {}
`
	tcx, r := runEagerSource(t, src, "2021")
	var impls []base.DefId
	for _, idx := range r.ownerIndexes() {
		info := r.Owner(base.DefId{Krate: r.Krate, Index: idx})
		if info.Kind == OwnerItem {
			if _, ok := info.Item.Kind.(*syntax.Impl); ok {
				impls = append(impls, base.DefId{Krate: r.Krate, Index: idx})
			}
		}
	}
	if len(impls) != 7 {
		t.Fatalf("found %d impls, want 7", len(impls))
	}
	heads := map[base.DefId]lower.PartialRes{}
	paths := 0
	for _, impl := range impls {
		pr, ok := r.ImplSelfTyHeadRes(tcx, impl)
		if ok {
			heads[impl] = pr
			paths++
		}
	}
	if paths != 6 {
		t.Errorf("%d impls with a path self type, want 6", paths)
	}
	for impl, pr := range heads {
		k := r.Owner(impl).Item.Kind.(*syntax.Impl)
		full, ok := r.lateOwner(tcx, impl).PartialRes(k.SelfTy.ID)
		if !ok || full != pr {
			t.Errorf("%s: header-only %v, full %v", tcx.DefPathDebugStr(impl), pr, full)
		}
		again, _ := r.ImplSelfTyHeadRes(tcx, impl)
		if again != pr {
			t.Errorf("%s: cached %v, computed %v", tcx.DefPathDebugStr(impl), again, pr)
		}
	}
}

// TestImplItemTraitItem checks that ImplItemTraitItem matches impl items to
// trait items hygienically, as full late resolution does: the macros 2.0
// `pub macro` defines `fn method` (def-site) and `fn $m` (= method,
// call-site), each implementing its own trait item.
func TestImplItemTraitItem(t *testing.T) {
	src := `#![feature(decl_macro)]
macro x($mac:ident, $tr:ident, $m:ident) {
    pub trait $tr { fn method(&self); fn $m(&self); type A; const C: u8; }
    pub macro $mac($t:ty) {
        impl $tr for $t { fn method(&self) {} fn $m(&self) {} type A = u8; const C: u8 = 0; }
    }
}
x!(tt, Tr, method);
struct C;
tt!(C);
trait Plain { fn f(); }
impl Plain for C { fn f() {} }
impl C { fn g() {} }
fn main() {}
`
	tcx, r := runEagerSource(t, src, "2021")
	seen := map[base.DefId]bool{}
	n := 0
	for _, idx := range r.ownerIndexes() {
		info := r.Owner(base.DefId{Krate: r.Krate, Index: idx})
		if info.Kind == OwnerItem || info.Assoc == nil || info.AssocCtxt == syntax.AssocTrait {
			continue
		}
		def := base.DefId{Krate: r.Krate, Index: idx}
		ti, ok := r.ImplItemTraitItem(tcx, def)
		full, fullOk := r.lateOwner(tcx, def).PartialRes(info.Assoc.ID)
		if ok != fullOk {
			t.Errorf("%s: header-only ok=%v, full ok=%v", tcx.DefPathDebugStr(def), ok, fullOk)
			continue
		}
		if !ok {
			continue
		}
		n++
		if want := full.Base.R.DefIdOf(); ti != want {
			t.Errorf("%s: header-only %s, full %s", tcx.DefPathDebugStr(def), tcx.DefPathDebugStr(ti), tcx.DefPathDebugStr(want))
		}
		if seen[ti] {
			t.Errorf("%s: trait item %s implemented twice", tcx.DefPathDebugStr(def), tcx.DefPathDebugStr(ti))
		}
		seen[ti] = true
	}
	if n != 5 {
		t.Errorf("%d trait impl items, want 5", n)
	}
}

// TestReleaseLateOwner checks that releasing an owner's late resolution
// keeps what its nested owners need: they still resolve, with the same
// results as without the release.
func TestReleaseLateOwner(t *testing.T) {
	src := `
trait Tr { fn m(&self) -> u8; }
struct S;
impl Tr for S { fn m(&self) -> u8 { const K: u8 = 1; K } }
fn outer<T: Tr>(t: T) -> u8 { fn inner() -> u8 { 2 } struct L; impl L { fn f() {} } inner() + t.m() }
fn main() {}
`
	want := map[base.DefId]int{}
	{
		tcx, r := runEagerSource(t, src, "2021")
		for _, d := range r.OwnerDefs() {
			want[d] = len(r.lateOwner(tcx, d).partial)
		}
	}
	tcx, r := runEagerSource(t, src, "2021")
	defs := r.OwnerDefs()
	released := 0
	for _, d := range defs { // parents before children (DefIndex order)
		if got := len(r.lateOwner(tcx, d).partial); got != want[d] {
			t.Errorf("%s: %d resolutions after releasing its parents, want %d", tcx.DefPathDebugStr(d), got, want[d])
		}
		r.ReleaseLateOwner(tcx, d)
		released++
	}
	if released < 8 {
		t.Fatalf("only %d owners", released)
	}
	defer func() {
		if x := recover(); x == nil {
			t.Errorf("reading a released owner did not panic")
		}
	}()
	r.lateOwner(tcx, defs[1]).PartialRes(0)
}

// TestImplTraitDefIdCache checks that ImplTraitDefId returns the same trait
// from its cache as when it computes it, for DefIndexes of every residue
// (the cache packs crate and index into one word).
func TestImplTraitDefIdCache(t *testing.T) {
	var b strings.Builder
	b.WriteString("trait T0 {}\ntrait T1 {}\ntrait T2 {}\ntrait T3 {}\n")
	for i := range 12 {
		fmt.Fprintf(&b, "struct S%d;\nimpl T%d for S%d {}\n", i, i%4, i)
	}
	b.WriteString("fn main() {}\n")
	tcx, r := runEagerSource(t, b.String(), "2021")
	n := 0
	for _, idx := range r.ownerIndexes() {
		info := r.Owner(base.DefId{Krate: r.Krate, Index: idx})
		if info.Kind != OwnerItem {
			continue
		}
		k, ok := info.Item.Kind.(*syntax.Impl)
		if !ok || k.OfTrait == nil {
			continue
		}
		impl := base.DefId{Krate: r.Krate, Index: idx}
		first, ok1 := r.ImplTraitDefId(tcx, impl)
		second, ok2 := r.ImplTraitDefId(tcx, impl)
		if !ok1 || !ok2 || first != second {
			t.Errorf("%s: computed %v, cached %v", tcx.DefPathDebugStr(impl), first, second)
		}
		n++
	}
	if n != 12 {
		t.Fatalf("checked %d impls, want 12", n)
	}
}
