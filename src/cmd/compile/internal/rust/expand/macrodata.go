package expand

import (
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/builtinmac"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/mbe"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/procmacro"
	"cmd/compile/internal/rust/session"
)

// This file converts between syntax extensions and the plain macro
// definition records of upstream crates (middle.MacroDefData, design §8.1
// "macro definitions"): a downstream crate invokes an upstream macro from
// that record alone (rustc's `CrateMetadata::load_macro` +
// `compile_macro`), never from the upstream crate's in-memory objects.

// MacroCache builds the syntax extensions of upstream macros from their
// MacroDefData, once per session and DefId (the first build of a DefId
// wins; builds are deterministic). It is safe for concurrent use: crates
// expand in parallel and share one cache.
type MacroCache struct {
	pool    *procmacro.Pool
	graph   *session.Graph
	entries sync.Map // base.DefId -> *macroEntry
}

type macroEntry struct {
	once sync.Once
	ext  *SyntaxExtension
	err  error
}

// NewMacroCache returns a cache loading proc-macro libraries from pool
// (nil when no proc macros can be expanded in this session).
func NewMacroCache(pool *procmacro.Pool) *MacroCache {
	return &MacroCache{pool: pool}
}

// SetCrates gives the cache the session's crate graph, which identifies
// the proc-macro crate (name, CARGO_PKG_VERSION) of every library it
// loads and so selects the library's purity class
// (procmacro.Library.SetIdentity). Without it libraries stay
// PurityUncached. Call it before the first Extension.
func (c *MacroCache) SetCrates(g *session.Graph) { c.graph = g }

// Extension returns the syntax extension of upstream macro def, described
// by d. A `macro_rules!`/`macro` body is compiled on first use; a builtin
// is looked up by name; a proc macro's library is loaded into the pool.
func (c *MacroCache) Extension(def base.DefId, d *middle.MacroDefData) (*SyntaxExtension, error) {
	v, ok := c.entries.Load(def)
	if !ok {
		v, _ = c.entries.LoadOrStore(def, &macroEntry{})
	}
	e := v.(*macroEntry)
	e.once.Do(func() { e.ext, e.err = c.build(def, d) })
	return e.ext, e.err
}

// build is rustc's `SyntaxExtension::new` over a decoded definition.
func (c *MacroCache) build(def base.DefId, d *middle.MacroDefData) (*SyntaxExtension, error) {
	ext := &SyntaxExtension{
		Span:                  d.Span,
		AllowInternalUnstable: d.AllowInternalUnstable,
		HelperAttrs:           d.HelperAttrs,
		Edition:               d.Edition,
		LocalInnerMacros:      d.LocalInnerMacros,
	}
	switch d.Kind {
	case middle.MacroDefRules, middle.MacroDefDecl:
		m, err := mbe.Compile(&mbe.Def{Name: d.Name, Span: d.Span, Body: d.Body,
			MacroRules: d.Kind == middle.MacroDefRules, Edition: d.Edition,
			Transparency: d.Transparency, LocalInnerMacros: d.LocalInnerMacros})
		if err != nil {
			return nil, err
		}
		ext.Kind = SyntaxExtensionKind{Tag: ExtMacroRules, MacroRules: m}
	case middle.MacroDefBuiltin:
		b, ok := builtinmac.Lookup(d.BuiltinName)
		if !ok {
			return nil, errorf(d.Span, "cannot find a built-in macro with name `%s`", d.BuiltinName)
		}
		ext.Kind = BuiltinExtKind(b)
		ext.BuiltinName = d.BuiltinName
		ext.CollapseDebuginfo = true
	case middle.MacroDefProcBang, middle.MacroDefProcAttr, middle.MacroDefProcDerive:
		if c.pool == nil {
			return nil, errorf(d.Span, "cannot expand proc macro `%s`: no proc-macro server in this session", d.Name)
		}
		lib, err := c.pool.Load(d.ProcMacro.Dylib)
		if err != nil {
			return nil, err
		}
		if c.graph != nil && int(def.Krate) < len(c.graph.Crates) {
			if pc := c.graph.Crate(def.Krate); pc != nil {
				lib.SetIdentity(pc.Name, pc.Env["CARGO_PKG_VERSION"])
			}
		}
		kind := procmacro.MacroBang
		switch d.Kind {
		case middle.MacroDefProcAttr:
			kind = procmacro.MacroAttr
		case middle.MacroDefProcDerive:
			kind = procmacro.MacroDerive
		}
		ext.Kind = ProcMacroExtKind(&ProcMacro{Lib: lib, Name: d.ProcMacro.Name, Kind: kind})
	default:
		base.Bugf("expand: macro definition kind %d", d.Kind)
	}
	return ext, nil
}

// MacroDefDataOf returns the record of a macro defined in the crate being
// compiled, from its syntax extension (what the metadata encoder and the
// in-memory crate store serve downstream). name is the macro's name and
// macroExport reports `#[macro_export]`.
func MacroDefDataOf(ext *SyntaxExtension, name string, macroExport bool) *middle.MacroDefData {
	d := &middle.MacroDefData{
		Name:                  name,
		Span:                  ext.Span,
		MacroKinds:            hir.MacroKinds(ext.MacroKinds()),
		Edition:               ext.Edition,
		LocalInnerMacros:      ext.LocalInnerMacros,
		MacroExport:           macroExport,
		AllowInternalUnstable: ext.AllowInternalUnstable,
		BuiltinName:           ext.BuiltinName,
		HelperAttrs:           ext.HelperAttrs,
	}
	k := &ext.Kind
	switch {
	case ext.BuiltinName != "":
		d.Kind = middle.MacroDefBuiltin
	case k.Tag == ExtMacroRules:
		md := k.MacroRules.Def()
		d.Kind = middle.MacroDefDecl
		if md.MacroRules {
			d.Kind = middle.MacroDefRules
		}
		d.Body = md.Body
		d.Transparency = md.Transparency
		d.LocalInnerMacros = md.LocalInnerMacros
	case k.ProcMacro != nil:
		d.ProcMacro = middle.ProcMacroRef{Dylib: k.ProcMacro.Lib.Path(), Name: k.ProcMacro.Name}
		switch k.ProcMacro.Kind {
		case procmacro.MacroAttr:
			d.Kind = middle.MacroDefProcAttr
		case procmacro.MacroDerive:
			d.Kind = middle.MacroDefProcDerive
		default:
			d.Kind = middle.MacroDefProcBang
		}
	default:
		base.Bugf("expand: MacroDefDataOf: extension kind %d of `%s` is not a macro definition", k.Tag, name)
	}
	return d
}
