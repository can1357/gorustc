package expand

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/builtinmac"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
)

// fakeResolver is a minimal Resolver for tests: macro_rules definitions
// are global by name (the latest visited definition wins), builtins and
// test proc macros are looked up by the last path segment, unknown
// attributes are inert.
type fakeResolver struct {
	t        testing.TB
	krate    *session.Crate
	next     syntax.NodeId
	macros   map[string]*SyntaxExtension
	builtins map[string]SyntaxExtensionKind
	procs    map[string]*SyntaxExtension
	parents  map[base.ExpnId]base.ExpnId
	derives  map[base.ExpnId][]DeriveResolution
	taken    map[base.ExpnId]bool
	copy     map[base.ExpnId]bool
	ord      map[base.ExpnId]bool
	implTr   map[syntax.NodeId]string
	visited  []base.ExpnId
	resolves int
	bodies   int
	// upstream are macros of other crates, served only as
	// middle.MacroDefData through cache.
	upstream map[string]upstreamMacro
	cache    *MacroCache
}

// upstreamMacro is an upstream macro as a downstream crate sees it.
type upstreamMacro struct {
	def  base.DefId
	data *middle.MacroDefData
}

func newFakeResolver(t testing.TB, krate *session.Crate) *fakeResolver {
	return &fakeResolver{
		t: t, krate: krate, next: syntax.CrateNodeId,
		macros:   map[string]*SyntaxExtension{},
		builtins: map[string]SyntaxExtensionKind{},
		procs:    map[string]*SyntaxExtension{},
		parents:  map[base.ExpnId]base.ExpnId{},
		derives:  map[base.ExpnId][]DeriveResolution{},
		taken:    map[base.ExpnId]bool{},
		copy:     map[base.ExpnId]bool{},
		ord:      map[base.ExpnId]bool{},
		implTr:   map[syntax.NodeId]string{},
	}
}

// EnterBody implements BodyResolver: the fake resolver has no per-unit
// state, so a body unit uses it directly (single goroutine in tests).
func (r *fakeResolver) EnterBody(owner base.DefId, ps ParentScopeData) Resolver {
	r.bodies++
	return r
}

func (r *fakeResolver) NextNodeId() syntax.NodeId {
	id := r.next
	r.next++
	return id
}

func (r *fakeResolver) InvocationParent(base.ExpnId) base.DefId { return base.NoDef }
func (r *fakeResolver) ResolveDollarCrates()                    {}
func (r *fakeResolver) DollarCrateName(sp base.Span) string     { return dollarCrateName(sp) }

// dollarCrateName resolves `$crate` as the tests need it: builtin macros
// are defined in `core`, macros with a MacroDefId in crate 1 in the
// upstream test crate `a`, every other macro in the local crate.
func dollarCrateName(sp base.Span) string {
	if sp.Ctxt != base.RootCtxt {
		d := sp.Ctxt.OuterExpnData()
		if d.MacroDefId.IsValid() && d.MacroDefId.Krate == 1 {
			return "a"
		}
		if _, ok := builtinExpnNames.Load(d.Kind.Name); ok && d.Kind.Tag == base.ExpnMacro {
			return "core"
		}
	}
	return "crate"
}

// builtinExpnNames are the macro names the fake resolver resolved to
// builtins (expansion data only records the name).
var builtinExpnNames sync.Map

// placeholderFinder records the parent expansion of every placeholder and
// registers macro definitions.
type placeholderFinder struct {
	syntax.DefaultVisitor
	r    *fakeResolver
	expn base.ExpnId
}

func (f *placeholderFinder) ph(id syntax.NodeId) { f.r.parents[PlaceholderToExpnId(id)] = f.expn }

func (f *placeholderFinder) VisitItem(v syntax.Visitor, it *syntax.Item) {
	switch k := it.Kind.(type) {
	case *syntax.MacCall:
		f.ph(it.ID)
		return
	case *syntax.ItemMacroDef:
		ext, _, err := CompileDeclarativeMacro(&k.Def, k.Ident, it.Attrs, it.Span, f.r.krate.Edition)
		if err != nil {
			f.r.t.Fatalf("compiling macro %s: %v", k.Ident.Name, err)
		}
		if ext.BuiltinName != "" {
			bk, ok := f.r.builtins[ext.BuiltinName]
			if !ok {
				f.r.t.Fatalf("cannot find a built-in macro with name `%s`", ext.BuiltinName)
			}
			ext.Kind = bk
		}
		f.r.macros[k.Ident.Name] = ext
	}
	syntax.WalkItem(v, it)
}

func (f *placeholderFinder) VisitAssocItem(v syntax.Visitor, it *syntax.AssocItem, c syntax.AssocCtxt) {
	if _, ok := it.Kind.(*syntax.MacCall); ok {
		f.ph(it.ID)
		return
	}
	syntax.WalkAssocItem(v, it, c)
}

func (f *placeholderFinder) VisitForeignItem(v syntax.Visitor, it *syntax.ForeignItem) {
	if _, ok := it.Kind.(*syntax.MacCall); ok {
		f.ph(it.ID)
		return
	}
	syntax.WalkForeignItem(v, it)
}

func (f *placeholderFinder) VisitStmt(v syntax.Visitor, s *syntax.Stmt) {
	if _, ok := s.Kind.(*syntax.MacCallStmt); ok {
		f.ph(s.ID)
		return
	}
	syntax.WalkStmt(v, s)
}

func (f *placeholderFinder) VisitExpr(v syntax.Visitor, e *syntax.Expr) {
	if _, ok := e.Kind.(*syntax.MacCall); ok {
		f.ph(e.ID)
		return
	}
	syntax.WalkExpr(v, e)
}

func (f *placeholderFinder) VisitPat(v syntax.Visitor, p *syntax.Pat) {
	if _, ok := p.Kind.(*syntax.MacCall); ok {
		f.ph(p.ID)
		return
	}
	syntax.WalkPat(v, p)
}

func (f *placeholderFinder) VisitTy(v syntax.Visitor, t *syntax.Ty) {
	if _, ok := t.Kind.(*syntax.MacCall); ok {
		f.ph(t.ID)
		return
	}
	syntax.WalkTy(v, t)
}

func (f *placeholderFinder) VisitArm(v syntax.Visitor, a *syntax.Arm) {
	if a.IsPlaceholder {
		f.ph(a.ID)
		return
	}
	syntax.WalkArm(v, a)
}

func (f *placeholderFinder) VisitFieldDef(v syntax.Visitor, x *syntax.FieldDef) {
	if x.IsPlaceholder {
		f.ph(x.ID)
		return
	}
	syntax.WalkFieldDef(v, x)
}

func (f *placeholderFinder) VisitVariant(v syntax.Visitor, x *syntax.Variant) {
	if x.IsPlaceholder {
		f.ph(x.ID)
		return
	}
	syntax.WalkVariant(v, x)
}

func (f *placeholderFinder) VisitCrate(v syntax.Visitor, c *syntax.Crate) {
	if c.IsPlaceholder {
		f.ph(c.ID)
		return
	}
	syntax.WalkCrate(v, c)
}

func (r *fakeResolver) VisitAstFragmentWithPlaceholders(expn base.ExpnId, frag *AstFragment) {
	r.visited = append(r.visited, expn)
	f := &placeholderFinder{r: r, expn: expn}
	visitFragment(frag, f)
}

// visitFragment walks a fragment with a read-only visitor.
func visitFragment(frag *AstFragment, v syntax.Visitor) {
	switch frag.Kind {
	case builtinmac.FragOptExpr, builtinmac.FragExpr, builtinmac.FragMethodReceiverExpr:
		if frag.Expr != nil {
			v.VisitExpr(v, frag.Expr)
		}
	case builtinmac.FragPat:
		v.VisitPat(v, frag.Pat)
	case builtinmac.FragTy:
		v.VisitTy(v, frag.Ty)
	case builtinmac.FragCrate:
		v.VisitCrate(v, frag.Crate)
	case builtinmac.FragStmts:
		for _, s := range frag.Stmts {
			v.VisitStmt(v, s)
		}
	case builtinmac.FragItems:
		for _, it := range frag.Items {
			v.VisitItem(v, it)
		}
	case builtinmac.FragTraitItems, builtinmac.FragImplItems, builtinmac.FragTraitImplItems:
		for _, it := range frag.AssocItems {
			v.VisitAssocItem(v, it, assocCtxtOf(frag.Kind))
		}
	case builtinmac.FragForeignItems:
		for _, it := range frag.ForeignItems {
			v.VisitForeignItem(v, it)
		}
	case builtinmac.FragArms:
		for _, a := range frag.Arms {
			v.VisitArm(v, a)
		}
	case builtinmac.FragFieldDefs:
		for _, x := range frag.FieldDefs {
			v.VisitFieldDef(v, x)
		}
	case builtinmac.FragVariants:
		for _, x := range frag.Variants {
			v.VisitVariant(v, x)
		}
	case builtinmac.FragParams:
		for _, x := range frag.Params {
			v.VisitParam(v, x)
		}
	case builtinmac.FragGenericParams:
		for _, x := range frag.GenericParams {
			v.VisitGenericParam(v, x)
		}
	case builtinmac.FragExprFields:
		for _, x := range frag.ExprFields {
			v.VisitExprField(v, x)
		}
	case builtinmac.FragPatFields:
		for _, x := range frag.PatFields {
			v.VisitPatField(v, x)
		}
	case builtinmac.FragWherePredicates:
		for _, x := range frag.WherePredicates {
			v.VisitWherePredicate(v, x)
		}
	}
}

func (r *fakeResolver) RegisterBuiltinMacro(name string, ext SyntaxExtensionKind) {
	r.builtins[name] = ext
}

func (r *fakeResolver) ExpansionForAstPass(callSite base.Span, pass base.AstPass, features []string, parentModule syntax.NodeId) base.ExpnId {
	return base.NewExpn(base.ExpnData{Kind: base.AstPassExpnKind(pass), CallSite: callSite, Edition: r.krate.Edition,
		MacroDefId: base.NoDef, ParentModule: base.NoDef})
}

func (r *fakeResolver) ResolveImports() {}

func pathString(p *syntax.Path) string {
	var sb strings.Builder
	for i, s := range p.Segments {
		if i > 0 {
			sb.WriteString("::")
		}
		if s.Ident.Name != syntax.KwPathRoot {
			sb.WriteString(s.Ident.Name)
		}
	}
	return sb.String()
}

// lookup finds the extension named name usable as kind.
func (r *fakeResolver) lookup(name string, kind base.MacroKind) *SyntaxExtension {
	ext, _ := r.lookupDef(name, kind)
	return ext
}

// lookupDef is lookup also returning the macro's DefId (NoDef for local
// and builtin macros).
func (r *fakeResolver) lookupDef(name string, kind base.MacroKind) (*SyntaxExtension, base.DefId) {
	want := MacroKindsOf(kind)
	if u, ok := r.upstream[name]; ok && MacroKinds(u.data.MacroKinds)&want != 0 {
		ext, err := r.cache.Extension(u.def, u.data)
		if err != nil {
			r.t.Fatalf("upstream macro %s: %v", name, err)
		}
		return ext, u.def
	}
	return r.lookupLocal(name, kind), base.NoDef
}

func (r *fakeResolver) lookupLocal(name string, kind base.MacroKind) *SyntaxExtension {
	want := MacroKindsOf(kind)
	if ext, ok := r.macros[name]; ok && ext.MacroKinds()&want != 0 {
		return ext
	}
	if ext, ok := r.procs[name]; ok && ext.MacroKinds()&want != 0 {
		return ext
	}
	if bk, ok := r.builtins[name]; ok {
		ext := DefaultSyntaxExtension(bk, r.krate.Edition)
		ext.BuiltinName = name
		if ext.MacroKinds()&want != 0 {
			return ext
		}
	}
	return nil
}

func (r *fakeResolver) ResolveMacroInvocation(invoc *Invocation, eagerRoot base.ExpnId, force bool) (*SyntaxExtension, error) {
	r.resolves++
	var path *syntax.Path
	switch invoc.Kind.Tag {
	case InvocBang:
		path = &invoc.Kind.Mac.Path
	case InvocAttr:
		path = &invoc.Kind.Attr.Normal.Item.Path
	case InvocDerive:
		path = &invoc.Kind.Path
	default:
		return nil, fmt.Errorf("fake resolver: glob delegation")
	}
	kind := invoc.MacroKind()
	name := path.Segments[len(path.Segments)-1].Ident.Name
	ext, macroDef := r.lookupDef(name, kind)
	if ext == nil {
		switch {
		case kind == base.MacroAttr:
			ext = NonMacroAttr(r.krate.Edition)
		case !force:
			return nil, ErrIndeterminate
		default:
			return nil, fmt.Errorf("cannot find macro `%s` in this scope", name)
		}
	}
	if ext.BuiltinName != "" {
		builtinExpnNames.Store(pathString(path), true)
	}
	parent := r.parents[invoc.ExpansionData.ID]
	invoc.ExpansionData.ID.SetExpnData(ext.ExpnData(parent, invoc.Span(), pathString(path), kind, macroDef, base.NoDef))
	return ext, nil
}

func (r *fakeResolver) HasDeriveCopy(e base.ExpnId) bool { return r.copy[e] }
func (r *fakeResolver) HasDeriveOrd(e base.ExpnId) bool  { return r.ord[e] }

func (r *fakeResolver) ResolveDerives(e base.ExpnId, force bool, paths func() []DeriveResolution) error {
	if _, ok := r.derives[e]; ok || r.taken[e] {
		return nil
	}
	res := paths()
	for i := range res {
		name := res[i].Path.Segments[len(res[i].Path.Segments)-1].Ident.Name
		res[i].Exts = r.lookup(name, base.MacroDerive)
		if res[i].Exts == nil {
			return fmt.Errorf("cannot find derive macro `%s` in this scope", name)
		}
		if name == "Copy" && res[i].Exts.BuiltinName != "" {
			r.copy[e] = true
		}
		if name == "Ord" && res[i].Exts.BuiltinName != "" {
			r.ord[e] = true
		}
	}
	r.derives[e] = res
	return nil
}

func (r *fakeResolver) TakeDeriveResolutions(e base.ExpnId) ([]DeriveResolution, bool) {
	res, ok := r.derives[e]
	if ok {
		delete(r.derives, e)
		r.taken[e] = true
	}
	return res, ok
}

func (r *fakeResolver) CfgAccessible(base.ExpnId, *syntax.Path) (bool, error) { return true, nil }
func (r *fakeResolver) MacroAccessible(_ base.ExpnId, p *syntax.Path) (bool, error) {
	name := p.Segments[len(p.Segments)-1].Ident.Name
	return r.lookup(name, base.MacroBang) != nil, nil
}
func (r *fakeResolver) DeclareProcMacro(syntax.NodeId)                 {}
func (r *fakeResolver) RegisteredAttrTools() map[string]base.Ident     { return nil }
func (r *fakeResolver) RegisterGlobDelegation(base.ExpnId)             {}
func (r *fakeResolver) InsertImplTraitName(id syntax.NodeId, n string) { r.implTr[id] = n }
func (r *fakeResolver) MarkScopeWithCompileError(syntax.NodeId)        {}
func (r *fakeResolver) GlobDelegationSuffixes(base.DefId, base.DefId, base.Span) ([]syntax.DelegationSuffix, error) {
	return nil, fmt.Errorf("fake resolver: glob delegation")
}

var _ Resolver = (*fakeResolver)(nil)
