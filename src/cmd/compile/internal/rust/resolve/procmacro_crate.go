package resolve

import (
	"os"
	"path/filepath"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/expand"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/procmacro"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// newProcMacroResolver builds the module graph of a proc-macro dependency
// compiled by the real rustc (hybrid mode): a crate root whose macro
// namespace holds one public Macro binding per macro the proc-macro
// server reports, in the server's order (rustc's metadata of a proc-macro
// crate). Derive helper attributes, which the server cannot report, are
// read from the crate's `#[proc_macro_derive(Name, attributes(..))]`
// attributes in its sources.
func (p *Program) newProcMacroResolver(tcx *middle.Ctxt, c *session.Crate) (*Resolver, error) {
	lib, err := p.pool.Load(c.ProcMacroDylib)
	if err != nil {
		return nil, err
	}
	lib.SetIdentity(c.Name, c.Env["CARGO_PKG_VERSION"])
	r := newResolver(p, tcx, c, nil, base.Span{})
	helpers := map[string][]string{}
	if c.RootFile != "" {
		collectDeriveHelpers(p.sess, c, helpers)
	}
	root := middle.CrateRoot(c.Num)
	// A bang proc macro's output is opaque: every body invoking one is
	// eager (frontend-design §2.A channel 6).
	r.itemCapable = map[string]bool{}
	for _, m := range lib.Macros() {
		if m.Kind == procmacro.MacroBang {
			r.itemCapable[m.Name] = true
		}
		var kind base.MacroKind
		switch m.Kind {
		case procmacro.MacroBang:
			kind = base.MacroBang
		case procmacro.MacroAttr:
			kind = base.MacroAttr
		default:
			kind = base.MacroDerive
		}
		def := tcx.CreateDef(root, defPathData(base.DefMacro, m.Name), middle.DefData{Kind: base.DefMacro, MacroKind: kind})
		r.setVis(def, ty.VisPublic)
		kinds := hir.MacroKindsOf(kind)
		r.macroKinds.set(def.Index, kinds)
		pm := &expand.ProcMacro{Lib: lib, Name: m.Name, Kind: m.Kind}
		ext, err := expand.NewSyntaxExtension(expand.ProcMacroExtKind(pm), base.Span{}, helpers[m.Name], c.Edition, m.Name, nil)
		if err != nil {
			return nil, err
		}
		r.localMacroMap.set(def.Index, ext)
		r.localMacroDefScopes.set(def.Index, r.GraphRoot)
		r.defineLocal(r.GraphRoot, base.Ident{Name: m.Name}, base.MacroNS, hir.DefRes(hir.MacroDefKind(kinds), def), ty.VisPublic, base.Span{}, base.RootExpn)
	}
	r.features = middle.NewFeatures(nil)
	r.rootOwner = &OwnerInfo{Def: root, NodeId: syntax.CrateNodeId, Kind: OwnerCrate, Container: base.NoDef, Unit: base.NoDef,
		ParentScope: ParentScope{Module: r.GraphRoot, MacroRules: &MacroRulesScopeRef{}}}
	r.frozen = true
	return r, nil
}

// declDeriveHelpers handles synstructure's `decl_derive!([Name,
// attributes(a, b)] => f);`, which expands to a `#[proc_macro_derive]`
// function and is how several proc-macro crates declare their derives.
func declDeriveHelpers(mac *syntax.MacCall, out map[string][]string) {
	segs := mac.Path.Segments
	if len(segs) == 0 || segs[len(segs)-1].Ident.Name != "decl_derive" || mac.Args.Tokens.IsEmpty() {
		return
	}
	first := mac.Args.Tokens.Get(0)
	if first.Group == nil || first.Group.Delim.Kind != syntax.DelimBracket {
		return
	}
	list, ok := syntax.MetaItemListFromTokens(first.Group.Stream)
	if !ok || len(list) == 0 {
		return
	}
	name, ok := list[0].Name()
	if !ok {
		return
	}
	var helpers []string
	if len(list) > 1 && list[1].Item != nil && list[1].Item.Path.Is("attributes") {
		for _, h := range list[1].Item.Kind.List {
			if n, ok := h.Name(); ok {
				helpers = append(helpers, n)
			}
		}
	}
	out[name] = helpers
}

// collectDeriveHelpers parses the proc-macro crate's sources (root file
// and the files of its out-of-line modules) and records the helper
// attributes of every `#[proc_macro_derive]`. cfg attributes are not
// evaluated: proc-macro crates do not cfg their derive declarations.
func collectDeriveHelpers(sess *session.Session, c *session.Crate, out map[string][]string) {
	ps := syntax.NewParseSess(sess.Sources)
	ps.DefaultEdition = c.Edition
	var walk func(items []*syntax.Item, dir string, depth int)
	parse := func(path string) []*syntax.Item {
		f, err := sess.Sources.LoadFile(path, c.Num, c.Edition)
		if err != nil {
			return nil
		}
		k, err := syntax.ParseFile(ps, f)
		if err != nil {
			return nil
		}
		return k.Items
	}
	walk = func(items []*syntax.Item, dir string, depth int) {
		for _, it := range items {
			if a := findAttr(it.Attrs, "proc_macro_derive"); a != nil {
				if name, hs, err := expand.ParseMacroNameAndHelperAttrs(a); err == nil && name != "" {
					out[name] = hs
				}
			}
			if mac, ok := it.Kind.(*syntax.MacCall); ok {
				declDeriveHelpers(mac, out)
			}
			m, ok := it.Kind.(*syntax.ItemMod)
			if !ok || depth > 8 {
				continue
			}
			if m.Inline {
				walk(m.Items, filepath.Join(dir, m.Ident.Name), depth+1)
				continue
			}
			var path string
			if pa := findAttr(it.Attrs, "path"); pa != nil {
				if v, ok := pa.ValueStr(); ok {
					path = filepath.Join(dir, v)
				}
			}
			if path == "" {
				path = filepath.Join(dir, m.Ident.Name+".rs")
				if _, err := os.Stat(path); err != nil {
					path = filepath.Join(dir, m.Ident.Name, "mod.rs")
				}
			}
			sub := filepath.Dir(path)
			if filepath.Base(path) != "mod.rs" {
				sub = filepath.Join(filepath.Dir(path), m.Ident.Name)
			}
			walk(parse(path), sub, depth+1)
		}
	}
	walk(parse(c.RootFile), filepath.Dir(c.RootFile), 0)
}
