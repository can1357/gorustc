package lower

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/builtinmac"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
)

// This file is test scaffolding: rustc's -Zunpretty=expanded output still
// contains the builtin macros whose expansion is an AST node that prints
// as the macro call (format_args!, asm!, ...). expandBuiltins expands
// those through package builtinmac so the test input is fully expanded.

// builtinsToExpand are the builtin macros left in -Zunpretty=expanded text.
var builtinsToExpand = map[string]bool{
	"format_args": true, "format_args_nl": true, "const_format_args": true,
	"asm": true, "naked_asm": true, "global_asm": true, "pattern_type": true,
}

// expandHost is a minimal builtinmac.Host for expanding the macros above.
type expandHost struct {
	t     testing.TB
	sess  *syntax.ParseSess
	crate *session.Crate
	expn  base.ExpnId
}

func (h *expandHost) CurrentExpansion() base.ExpnId { return h.expn }
func (h *expandHost) Crate() *session.Crate         { return h.crate }
func (h *expandHost) ParseSess() *syntax.ParseSess  { return h.sess }
func (h *expandHost) ModPath() []base.Ident         { return []base.Ident{{Name: h.crate.Name}} }
func (h *expandHost) FileDisplayName(f *base.SourceFile) string {
	return f.Path
}
func (h *expandHost) RootPath() string { return h.crate.WorkDir }
func (h *expandHost) ResolvePath(path string, sp base.Span) (string, error) {
	return filepath.Join(h.crate.WorkDir, path), nil
}
func (h *expandHost) LoadSourceFile(path string) (*base.SourceFile, error) {
	return h.sess.SourceMap.LoadFile(path, 0, h.crate.Edition)
}
func (h *expandHost) LoadBinaryFile(path string) ([]byte, base.Span, error) {
	b, err := os.ReadFile(path)
	return b, base.Span{}, err
}
func (h *expandHost) RecordEnvDep(name, value string, present bool) {}
func (h *expandHost) SetIncludeDir(dir string)                      {}
func (h *expandHost) ForceMode() bool                               { return true }
func (h *expandHost) MacroAccessible(path *syntax.Path) bool {
	_, ok := builtinmac.Lookup(path.Segments[len(path.Segments)-1].Ident.Name)
	return ok
}
func (h *expandHost) FullyExpandFragment(frag builtinmac.AstFragment, monotonic bool) (builtinmac.AstFragment, error) {
	if frag.Kind != builtinmac.FragExpr {
		return frag, nil
	}
	for {
		m, ok := frag.Expr.Kind.(*syntax.MacCall)
		if !ok {
			return frag, nil
		}
		f, err := h.expand(m, builtinmac.FragExpr)
		if err != nil {
			return builtinmac.AstFragment{}, err
		}
		frag = f
	}
}
func (h *expandHost) ParseAstFragment(ts syntax.TokenStream, kind builtinmac.AstFragmentKind, siteSpan, armSpan base.Span) (builtinmac.AstFragment, error) {
	p := syntax.NewParser(h.sess, ts)
	f := builtinmac.AstFragment{Kind: kind}
	var err error
	switch kind {
	case builtinmac.FragExpr, builtinmac.FragOptExpr:
		f.Expr, err = p.ParseExprToEOF()
	case builtinmac.FragItems:
		f.Items, err = p.ParseItemsToEOF()
	case builtinmac.FragStmts:
		f.Stmts, err = p.ParseStmtsToEOF()
	case builtinmac.FragTy:
		f.Ty, err = p.ParseTyToEOF()
	default:
		h.t.Fatalf("expandHost.ParseAstFragment: kind %s", kind.Name())
	}
	return f, err
}
func (h *expandHost) FeatureEnabled(name string) bool                          { return true }
func (h *expandHost) AllowInternalUnstable(e base.ExpnId, feature string) bool { return false }
func (h *expandHost) ShouldTest() bool                                         { return false }
func (h *expandHost) ResolveDerives(func() []builtinmac.DeriveResolution) error {
	return nil
}
func (h *expandHost) HasDeriveCopy(e base.ExpnId) bool              { return false }
func (h *expandHost) HasDeriveOrd(e base.ExpnId) bool               { return false }
func (h *expandHost) CfgAccessible(path *syntax.Path) (bool, error) { return true, nil }
func (h *expandHost) CfgEval(a builtinmac.Annotatable) (builtinmac.Annotatable, error) {
	return a, nil
}
func (h *expandHost) ExpansionForAstPass(callSite base.Span, pass base.AstPass, features []string, parentModule syntax.NodeId) base.ExpnId {
	return base.NewExpn(base.DefaultExpnData(base.AstPassExpnKind(pass), callSite, h.crate.Edition, base.NoDef, base.NoDef))
}
func (h *expandHost) DeclareProcMacro(id syntax.NodeId) {}
func (h *expandHost) MarkScopeWithCompileError()        {}

// expand expands one builtin bang macro call into a fragment of kind k.
func (h *expandHost) expand(m *syntax.MacCall, k builtinmac.AstFragmentKind) (builtinmac.AstFragment, error) {
	name := m.Path.Segments[len(m.Path.Segments)-1].Ident.Name
	b, ok := builtinmac.Lookup(name)
	if !ok || b.Kind != builtinmac.BuiltinBang {
		h.t.Fatalf("no bang builtin %q", name)
	}
	saved := h.expn
	defer func() { h.expn = saved }()
	d := base.DefaultExpnData(base.MacroExpnKind(base.MacroBang, name), m.Span(), base.Edition2024, base.NoDef, base.NoDef)
	d.Parent = h.expn
	h.expn = base.NewExpn(d)
	r, err := b.Bang(builtinmac.NewExtCtxt(h), m.Span(), m.Args.Tokens)
	if err != nil {
		return builtinmac.AstFragment{}, err
	}
	f, ok, err := r.Make(k)
	if err != nil {
		return builtinmac.AstFragment{}, err
	}
	if !ok {
		h.t.Fatalf("%s! does not expand to %s", name, k.Name())
	}
	return f, nil
}

// builtinExpander replaces the builtin macro calls of a crate by their
// expansion.
type builtinExpander struct {
	syntax.DefaultMutVisitor
	h *expandHost
}

func macName(m *syntax.MacCall) string { return m.Path.Segments[len(m.Path.Segments)-1].Ident.Name }

func (x *builtinExpander) VisitExpr(v syntax.MutVisitor, e *syntax.Expr) {
	if m, ok := e.Kind.(*syntax.MacCall); ok && builtinsToExpand[macName(m)] {
		f, err := x.h.expand(m, builtinmac.FragExpr)
		if err != nil {
			x.h.t.Fatalf("expanding %s!: %v", macName(m), err)
		}
		attrs := e.Attrs
		*e = *f.Expr
		e.Attrs = append(attrs, e.Attrs...)
	}
	syntax.MutWalkExpr(v, e)
}

// VisitTy expands type macros (pattern_type!).
func (x *builtinExpander) VisitTy(v syntax.MutVisitor, t *syntax.Ty) {
	if m, ok := t.Kind.(*syntax.MacCall); ok && builtinsToExpand[macName(m)] {
		f, err := x.h.expand(m, builtinmac.FragTy)
		if err != nil {
			x.h.t.Fatalf("expanding %s!: %v", macName(m), err)
		}
		*t = *f.Ty
	}
	syntax.MutWalkTy(v, t)
}

// VisitPat expands `deref!(p)`, core's `builtin # deref(p)` macro (how
// -Zunpretty=expanded prints box and deref patterns).
func (x *builtinExpander) VisitPat(v syntax.MutVisitor, p *syntax.Pat) {
	if m, ok := p.Kind.(*syntax.MacCall); ok && macName(m) == "deref" {
		inner, err := syntax.NewParser(x.h.sess, m.Args.Tokens).ParsePatToEOF()
		if err != nil {
			x.h.t.Fatalf("expanding deref!: %v", err)
		}
		p.Kind = &syntax.PatDeref{Pat: inner}
	}
	syntax.MutWalkPat(v, p)
}

func (x *builtinExpander) FlatMapStmt(v syntax.MutVisitor, s *syntax.Stmt, out []*syntax.Stmt) []*syntax.Stmt {
	if m, ok := s.Kind.(*syntax.MacCallStmt); ok && builtinsToExpand[macName(m.Mac)] {
		e := &syntax.Expr{Kind: m.Mac, Span: s.Span, Attrs: m.Attrs}
		if m.Style == syntax.MacStmtNoBraces {
			s.Kind = &syntax.StmtExpr{Expr: e}
		} else {
			s.Kind = &syntax.StmtSemi{Expr: e}
		}
	}
	return syntax.MutWalkFlatMapStmt(v, s, out)
}

func (x *builtinExpander) FlatMapItem(v syntax.MutVisitor, it *syntax.Item, out []*syntax.Item) []*syntax.Item {
	if m, ok := it.Kind.(*syntax.MacCall); ok && builtinsToExpand[macName(m)] {
		f, err := x.h.expand(m, builtinmac.FragItems)
		if err != nil {
			x.h.t.Fatalf("expanding %s!: %v", macName(m), err)
		}
		for _, ni := range f.Items {
			out = x.FlatMapItem(v, ni, out)
		}
		return out
	}
	x.expandDefineOpaque(&it.Attrs, builtinmac.Annotatable{Kind: builtinmac.AnnItem, Item: it})
	v.VisitItem(v, it)
	return append(out, it)
}

func (x *builtinExpander) FlatMapAssocItem(v syntax.MutVisitor, it *syntax.AssocItem, ctxt syntax.AssocCtxt, out []*syntax.AssocItem) []*syntax.AssocItem {
	x.expandDefineOpaque(&it.Attrs, builtinmac.Annotatable{Kind: builtinmac.AnnAssocItem, AssocItem: it, AssocCtxt: ctxt})
	v.VisitAssocItem(v, it, ctxt)
	return append(out, it)
}

// expandDefineOpaque runs the builtin `#[define_opaque]` attribute macro,
// which -Zunpretty=expanded prints back as an attribute.
func (x *builtinExpander) expandDefineOpaque(attrs *[]*syntax.Attribute, a builtinmac.Annotatable) {
	for i, at := range *attrs {
		if !at.HasName("define_opaque") {
			continue
		}
		m, ok := at.Meta()
		if !ok {
			x.h.t.Fatalf("malformed #[define_opaque]")
		}
		*attrs = append((*attrs)[:i:i], (*attrs)[i+1:]...)
		b, _ := builtinmac.Lookup("define_opaque")
		if _, err := b.Attr(builtinmac.NewExtCtxt(x.h), at.Span, m, a, false); err != nil {
			x.h.t.Fatalf("expanding #[define_opaque]: %v", err)
		}
		return
	}
}

// patternTypeText matches the `T is const lo..=const hi` pattern types
// -Zunpretty=expanded prints (not valid syntax).
var patternTypeText = regexp.MustCompile(`= (\w+) is ([^;]*);`)

// unprintPatternTypes turns printed pattern types back into
// pattern_type! calls.
func unprintPatternTypes(src string) string {
	return patternTypeText.ReplaceAllStringFunc(src, func(m string) string {
		sm := patternTypeText.FindStringSubmatch(m)
		return "= pattern_type!(" + sm[1] + " is " + strings.ReplaceAll(sm[2], "const ", "") + ");"
	})
}

// unprintContracts turns the contract clauses -Zunpretty=expanded prints,
// `rustc_requires(|| cond)` and `rustc_ensures(expr)`, back into the
// `contract_requires { cond }` / `contract_ensures (expr)` the contract
// attribute macros produce. Requires-declarations are not printed by rustc,
// so snippets must not use them.
func unprintContracts(src string) string {
	var sb strings.Builder
	for {
		i := strings.Index(src, "rustc_requires(")
		j := strings.Index(src, "rustc_ensures(")
		if i < 0 && j < 0 {
			sb.WriteString(src)
			return sb.String()
		}
		requires := i >= 0 && (j < 0 || i < j)
		k, kw := j, "rustc_ensures("
		if requires {
			k, kw = i, "rustc_requires("
		}
		sb.WriteString(src[:k])
		open := k + len(kw) - 1
		end := open
		for depth := 0; ; end++ {
			switch src[end] {
			case '(':
				depth++
			case ')':
				depth--
			}
			if depth == 0 {
				break
			}
		}
		inner := src[open+1 : end]
		if requires {
			sb.WriteString(" contract_requires { " + strings.TrimPrefix(inner, "|| ") + " }")
		} else {
			sb.WriteString(" contract_ensures (" + inner + ")")
		}
		src = src[end+1:]
	}
}

// unprintExpanded turns the parts of -Zunpretty=expanded text that are not
// valid source back into source.
func unprintExpanded(src string) string { return unprintContracts(unprintPatternTypes(src)) }

// expandBuiltins expands the builtin macros left in krate.
func expandBuiltins(t testing.TB, sess *syntax.ParseSess, name string, ed base.Edition, krate *syntax.Crate) {
	wd, _ := os.Getwd()
	h := &expandHost{t: t, sess: sess, expn: base.RootExpn,
		crate: &session.Crate{Name: name, Edition: ed, Cfg: session.NewCfgSet(), WorkDir: wd}}
	x := &builtinExpander{h: h}
	syntax.MutWalkCrate(x, krate)
}
