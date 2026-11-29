package syntax

import (
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"

	"cmd/compile/internal/rust/base"
)

// This file ports the attribute part of rustc_ast::ast and rustc_ast::attr.

// AttrId distinguishes attributes; ids come from an [AttrIdGenerator].
type AttrId uint32

// AttrIdGenerator hands out unique attribute ids. It is safe for
// concurrent use.
type AttrIdGenerator struct {
	next atomic.Uint32
}

// MkAttrId returns a fresh id.
func (g *AttrIdGenerator) MkAttrId() AttrId { return AttrId(g.next.Add(1) - 1) }

// AttrKind is the tag of an Attribute.
type AttrKind uint8

const (
	// AttrNormal is `#[path args]`.
	AttrNormal AttrKind = iota
	// AttrDocComment is a sugared doc comment.
	AttrDocComment
	// AttrSynthetic is a trace of an expanded `cfg`/`cfg_attr`, invisible
	// to proc macros.
	AttrSynthetic
	// AttrGenerated is an attribute created by a builtin macro.
	AttrGenerated
)

// Attribute is an outer or inner attribute or doc comment.
type Attribute struct {
	Kind AttrKind
	// Normal is set for AttrNormal.
	Normal *NormalAttr
	// DocKind and Doc are set for AttrDocComment; Doc is the comment text
	// without the opener/closer.
	DocKind CommentKind
	Doc     string
	// Synthetic is set for AttrSynthetic.
	Synthetic *SyntheticAttr
	// Generated is set for AttrGenerated.
	Generated GeneratedAttr

	ID    AttrId
	Style AttrStyle
	Span  base.Span
}

// NormalAttr is the payload of a normal attribute. Tokens holds the token
// trees of the whole attribute (`#[...]` / `#![...]`).
type NormalAttr struct {
	Item   AttrItem
	Tokens TokenStream
}

// AttrItem is `unsafe(path args)` or `path args` inside `#[...]`.
type AttrItem struct {
	Unsafety Safety
	Path     Path
	Args     AttrArgs
	Span     base.Span
}

// AttrArgsKind is the tag of AttrArgs.
type AttrArgsKind uint8

const (
	AttrArgsEmpty     AttrArgsKind = iota // `#[attr]`
	AttrArgsDelimited                     // `#[attr(...)]`, `#[attr[...]]`, `#[attr{...}]`
	AttrArgsEq                            // `#[attr = expr]`
)

// AttrArgs are an attribute's arguments. Delim is set for
// AttrArgsDelimited; EqSpan and Expr for AttrArgsEq.
type AttrArgs struct {
	Kind   AttrArgsKind
	Delim  DelimArgs
	EqSpan base.Span
	Expr   *Expr
}

// ArgsSpan returns the span of the arguments.
func (a *AttrArgs) ArgsSpan() (base.Span, bool) {
	switch a.Kind {
	case AttrArgsDelimited:
		return a.Delim.DSpan.Entire(), true
	case AttrArgsEq:
		return a.EqSpan.To(a.Expr.Span), true
	}
	return base.Span{}, false
}

// SyntheticAttrKind is the tag of a SyntheticAttr.
type SyntheticAttrKind uint8

const (
	SyntheticCfgTrace SyntheticAttrKind = iota
	SyntheticCfgAttrTrace
)

// SyntheticAttr records an expanded `cfg` or `cfg_attr` and its predicate.
type SyntheticAttr struct {
	Kind  SyntheticAttrKind
	Entry CfgEntry
}

// CfgEntryKind is the tag of a CfgEntry.
type CfgEntryKind uint8

const (
	CfgAll CfgEntryKind = iota
	CfgAny
	CfgNot
	CfgBool
	CfgNameValue
	CfgVersion
)

// CfgEntry is a parsed cfg predicate. Fields per kind: All/Any: Items.
// Not: Items[0]. Bool: Bool. NameValue: Name, Value/HasValue. Version:
// Version (nil when unparseable).
type CfgEntry struct {
	Kind     CfgEntryKind
	Items    []*CfgEntry
	Bool     bool
	Name     string
	Value    string
	HasValue bool
	Version  *RustcVersion
	Span     base.Span
}

// String renders the predicate as rustc's Display.
func (c *CfgEntry) String() string {
	var sb strings.Builder
	c.write(&sb)
	return sb.String()
}

func (c *CfgEntry) write(sb *strings.Builder) {
	switch c.Kind {
	case CfgAll, CfgAny:
		if c.Kind == CfgAll {
			sb.WriteString("all(")
		} else {
			sb.WriteString("any(")
		}
		for i, e := range c.Items {
			if i > 0 {
				sb.WriteString(", ")
			}
			e.write(sb)
		}
		sb.WriteByte(')')
	case CfgNot:
		sb.WriteString("not(")
		c.Items[0].write(sb)
		sb.WriteByte(')')
	case CfgBool:
		sb.WriteString(strconv.FormatBool(c.Bool))
	case CfgNameValue:
		sb.WriteString(c.Name)
		if c.HasValue {
			sb.WriteString(" = ")
			sb.WriteString(rustDebugStr(c.Value))
		}
	case CfgVersion:
		if c.Version != nil {
			sb.WriteString(c.Version.String())
		}
	}
}

// RustcVersion is a `major.minor.patch` compiler version.
type RustcVersion struct {
	Major, Minor, Patch uint16
}

// String renders the version as "1.2.3".
func (v RustcVersion) String() string { return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch) }

// ParseRustcVersionStrict parses exactly `<major>.<minor>.<patch>`.
func ParseRustcVersionStrict(s string) (RustcVersion, bool) {
	parts := strings.SplitN(s, ".", 3)
	if len(parts) != 3 {
		return RustcVersion{}, false
	}
	var v [3]uint16
	for i, p := range parts {
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil {
			return RustcVersion{}, false
		}
		v[i] = uint16(n)
	}
	return RustcVersion{v[0], v[1], v[2]}, true
}

// GeneratedAttrKind is the tag of a GeneratedAttr.
type GeneratedAttrKind uint8

const (
	GenAutomaticallyDerived GeneratedAttrKind = iota
	GenRustcConstUnstableDerived
	GenInline
	GenDocHidden
	GenCoverageOff
	GenRustcTestMarker
)

// GeneratedAttr is an attribute produced by a builtin macro;
// TestPath is set for GenRustcTestMarker.
type GeneratedAttr struct {
	Kind     GeneratedAttrKind
	TestPath string
}

// Path returns the attribute's path segments.
func (g *GeneratedAttr) Path() []string {
	switch g.Kind {
	case GenAutomaticallyDerived:
		return []string{"automatically_derived"}
	case GenRustcConstUnstableDerived:
		return []string{"rustc_const_unstable"}
	case GenInline:
		return []string{"inline"}
	case GenDocHidden:
		return []string{"doc"}
	case GenCoverageOff:
		return []string{"coverage"}
	}
	return []string{"rustc_test_marker"}
}

// Descr renders the attribute as source text.
func (g *GeneratedAttr) Descr() string {
	switch g.Kind {
	case GenAutomaticallyDerived:
		return "#[automatically_derived]"
	case GenRustcConstUnstableDerived:
		return `#[rustc_const_unstable(feature = "derive_const", issue = "143874")]`
	case GenInline:
		return "#[inline]"
	case GenDocHidden:
		return "#[doc(hidden)]"
	case GenCoverageOff:
		return "#[coverage(off)]"
	}
	return `#[rustc_test_marker = "` + g.TestPath + `"]`
}

// IsWord reports whether the generated attribute has no arguments.
func (g *GeneratedAttr) IsWord() bool {
	return g.Kind == GenAutomaticallyDerived || g.Kind == GenInline
}

// ValueStr returns the `= "value"` of the generated attribute.
func (g *GeneratedAttr) ValueStr() (string, bool) {
	if g.Kind == GenRustcTestMarker {
		return g.TestPath, true
	}
	return "", false
}

// Name returns the attribute name of a single-segment attribute.
func (a *Attribute) Name() (string, bool) {
	switch a.Kind {
	case AttrNormal:
		return a.Normal.Item.Name()
	case AttrGenerated:
		if p := a.Generated.Path(); len(p) == 1 {
			return p[0], true
		}
	}
	return "", false
}

// HasName reports whether the attribute's only path segment is name.
func (a *Attribute) HasName(name string) bool {
	n, ok := a.Name()
	return ok && n == name
}

// HasAnyName reports whether the attribute's only path segment is one of
// names.
func (a *Attribute) HasAnyName(names ...string) bool {
	n, ok := a.Name()
	if !ok {
		return false
	}
	for _, x := range names {
		if x == n {
			return true
		}
	}
	return false
}

// PathMatches reports whether the attribute's path is exactly names.
func (a *Attribute) PathMatches(names ...string) bool {
	switch a.Kind {
	case AttrNormal:
		return a.Normal.Item.Path.Matches(names...)
	case AttrGenerated:
		p := a.Generated.Path()
		if len(p) != len(names) {
			return false
		}
		for i := range p {
			if p[i] != names[i] {
				return false
			}
		}
		return true
	}
	return false
}

// AttrPath returns the attribute's path segment names.
func (a *Attribute) AttrPath() []string {
	switch a.Kind {
	case AttrNormal:
		segs := a.Normal.Item.Path.Segments
		out := make([]string, len(segs))
		for i := range segs {
			out[i] = segs[i].Ident.Name
		}
		return out
	case AttrSynthetic:
		if a.Synthetic.Kind == SyntheticCfgTrace {
			return []string{"cfg"}
		}
		return []string{"cfg_attr"}
	case AttrDocComment:
		return []string{"doc"}
	}
	return a.Generated.Path()
}

// IsDocComment reports whether a is a sugared doc comment.
func (a *Attribute) IsDocComment() bool { return a.Kind == AttrDocComment }

// IsWord reports whether a has no arguments.
func (a *Attribute) IsWord() bool {
	switch a.Kind {
	case AttrNormal:
		return a.Normal.Item.Args.Kind == AttrArgsEmpty
	case AttrSynthetic:
		base.Bugf("Attribute.IsWord on synthetic attribute")
	case AttrGenerated:
		return a.Generated.IsWord()
	}
	return false
}

// ValueStr returns the string of `#[attr = "value"]`. Doc comments and
// `#[attr("value")]` yield false.
func (a *Attribute) ValueStr() (string, bool) {
	switch a.Kind {
	case AttrNormal:
		return a.Normal.Item.ValueStr()
	case AttrSynthetic:
		base.Bugf("Attribute.ValueStr on synthetic attribute")
	case AttrGenerated:
		return a.Generated.ValueStr()
	}
	return "", false
}

// ValueSpan returns the span of the value in `#[attr = value]`.
func (a *Attribute) ValueSpan() (base.Span, bool) {
	if a.Kind == AttrNormal && a.Normal.Item.Args.Kind == AttrArgsEq {
		return a.Normal.Item.Args.Expr.Span, true
	}
	return base.Span{}, false
}

// DocStr returns the documentation of a doc comment or `#[doc = "..."]`.
func (a *Attribute) DocStr() (string, bool) {
	switch a.Kind {
	case AttrDocComment:
		return a.Doc, true
	case AttrNormal:
		if a.Normal.Item.Path.Is("doc") {
			return a.Normal.Item.ValueStr()
		}
	}
	return "", false
}

// IsProcMacroAttr reports whether a is `proc_macro`,
// `proc_macro_attribute` or `proc_macro_derive`.
func (a *Attribute) IsProcMacroAttr() bool {
	return a.HasAnyName("proc_macro", "proc_macro_attribute", "proc_macro_derive")
}

// Meta returns the attribute as a meta item, if it has meta item form.
func (a *Attribute) Meta() (*MetaItem, bool) {
	if a.Kind != AttrNormal {
		return nil, false
	}
	return a.Normal.Item.Meta(a.Span)
}

// MetaItemList returns the parsed list of `#[attr(a, b = "c")]`; it is
// false for other forms or when the list is not in meta item form.
func (a *Attribute) MetaItemList() ([]MetaItemInner, bool) {
	if a.Kind != AttrNormal {
		return nil, false
	}
	return a.Normal.Item.MetaItemList()
}

// AttrTokens returns the token trees of the attribute as written, as
// rustc's `append_token_trees_to`: the stored tokens of a normal attribute
// or a doc comment token. Synthetic attributes have no tokens; generated
// attributes cannot re-enter the parser and are reported as unsupported.
func (a *Attribute) AttrTokens() TokenStream {
	switch a.Kind {
	case AttrNormal:
		return a.Normal.Tokens
	case AttrSynthetic:
		return TokenStream{}
	case AttrDocComment:
		return TokenStreamAlone(NewDocCommentToken(a.DocKind, a.Style, a.Doc, a.Span))
	}
	base.Unsupportedf(a.Span, "generated attribute `%s` cannot re-enter the parser", a.Generated.Descr())
	return TokenStream{}
}

// Name returns the name of a single-segment attribute path.
func (ai *AttrItem) Name() (string, bool) {
	if len(ai.Path.Segments) == 1 {
		return ai.Path.Segments[0].Ident.Name, true
	}
	return "", false
}

// MetaItemList parses `(a, b = "c")` arguments.
func (ai *AttrItem) MetaItemList() ([]MetaItemInner, bool) {
	if ai.Args.Kind == AttrArgsDelimited && ai.Args.Delim.Delim.Kind == DelimParen {
		return MetaItemListFromTokens(ai.Args.Delim.Tokens)
	}
	return nil, false
}

// ValueStr returns the string value of `attr = "value"`.
func (ai *AttrItem) ValueStr() (string, bool) {
	if ai.Args.Kind != AttrArgsEq {
		return "", false
	}
	l, ok := ai.Args.Expr.Kind.(*ExprLit)
	if !ok {
		return "", false
	}
	v, err := LitValueFromToken(l.Lit)
	if err != nil {
		return "", false
	}
	return v.AsStr()
}

// Meta converts the attribute item into a meta item spanning span.
func (ai *AttrItem) Meta(span base.Span) (*MetaItem, bool) {
	k, ok := ai.MetaKind()
	if !ok {
		return nil, false
	}
	return &MetaItem{Path: ai.Path, Kind: k, Span: span}, true
}

// MetaKind converts the attribute arguments into a meta item kind.
func (ai *AttrItem) MetaKind() (MetaItemKind, bool) {
	switch ai.Args.Kind {
	case AttrArgsEmpty:
		return MetaItemKind{Kind: MetaWord}, true
	case AttrArgsDelimited:
		if ai.Args.Delim.Delim.Kind != DelimParen {
			return MetaItemKind{}, false
		}
		l, ok := MetaItemListFromTokens(ai.Args.Delim.Tokens)
		return MetaItemKind{Kind: MetaList, List: l}, ok
	}
	l, ok := ai.Args.Expr.Kind.(*ExprLit)
	if !ok {
		return MetaItemKind{}, false
	}
	lit, err := MetaItemLitFromTokenLit(l.Lit, ai.Args.Expr.Span)
	if err != nil {
		return MetaItemKind{}, false
	}
	return MetaItemKind{Kind: MetaNameValue, Lit: lit}, true
}

// MetaItem is a restricted attribute form: `path`, `path(list)` or
// `path = lit`.
type MetaItem struct {
	Unsafety Safety
	Path     Path
	Kind     MetaItemKind
	Span     base.Span
}

// MetaKindTag is the tag of a MetaItemKind.
type MetaKindTag uint8

const (
	MetaWord      MetaKindTag = iota // `#[test]`
	MetaList                         // `#[derive(..)]`
	MetaNameValue                    // `#[feature = "foo"]`
)

// MetaItemKind is the part of a meta item after its path.
type MetaItemKind struct {
	Kind MetaKindTag
	List []MetaItemInner // for MetaList
	Lit  MetaItemLit     // for MetaNameValue
}

// MetaItemInner is an element of a meta item list: a meta item or a
// literal (exactly one is non-nil).
type MetaItemInner struct {
	Item *MetaItem
	Lit  *MetaItemLit
}

// MetaItemLit is a literal in a meta item.
type MetaItemLit struct {
	Symbol string
	Suffix string
	Kind   LitValue
	Span   base.Span
}

// MetaItemLitFromTokenLit converts a token literal.
func MetaItemLitFromTokenLit(l Lit, span base.Span) (MetaItemLit, error) {
	v, err := LitValueFromToken(l)
	if err != nil {
		return MetaItemLit{}, err
	}
	return MetaItemLit{Symbol: l.Symbol, Suffix: l.Suffix, Kind: v, Span: span}, nil
}

// MetaItemLitFromToken converts a literal (or `true`/`false`) token.
func MetaItemLitFromToken(t Token) (MetaItemLit, bool) {
	l, ok := LitFromToken(t)
	if !ok {
		return MetaItemLit{}, false
	}
	m, err := MetaItemLitFromTokenLit(l, t.Span)
	return m, err == nil
}

// AsTokenLit converts the meta item literal back to a token literal.
func (m *MetaItemLit) AsTokenLit() Lit { return m.Kind.TokenLit(m.Symbol, m.Suffix) }

// Ident returns the identifier of a single-segment meta item.
func (m *MetaItem) Ident() (base.Ident, bool) {
	if len(m.Path.Segments) == 1 {
		return m.Path.Segments[0].Ident, true
	}
	return base.Ident{}, false
}

// Name returns the name of a single-segment meta item.
func (m *MetaItem) Name() (string, bool) {
	id, ok := m.Ident()
	return id.Name, ok
}

// HasName reports whether the meta item's path is the single segment name.
func (m *MetaItem) HasName(name string) bool { return m.Path.Is(name) }

// IsWord reports whether m has no arguments.
func (m *MetaItem) IsWord() bool { return m.Kind.Kind == MetaWord }

// MetaItemList returns the list of a list meta item.
func (m *MetaItem) MetaItemList() ([]MetaItemInner, bool) {
	return m.Kind.List, m.Kind.Kind == MetaList
}

// NameValueLiteral returns the literal of `name = lit`.
func (m *MetaItem) NameValueLiteral() (*MetaItemLit, bool) {
	if m.Kind.Kind == MetaNameValue {
		return &m.Kind.Lit, true
	}
	return nil, false
}

// ValueStr returns the string of `name = "value"`.
func (m *MetaItem) ValueStr() (string, bool) {
	if m.Kind.Kind == MetaNameValue {
		return m.Kind.Lit.Kind.AsStr()
	}
	return "", false
}

// Span returns the span of the list element.
func (mi *MetaItemInner) Span() base.Span {
	if mi.Item != nil {
		return mi.Item.Span
	}
	return mi.Lit.Span
}

// Ident returns the identifier of a single-segment meta item element.
func (mi *MetaItemInner) Ident() (base.Ident, bool) {
	if mi.Item == nil {
		return base.Ident{}, false
	}
	return mi.Item.Ident()
}

// Name returns the name of a single-segment meta item element.
func (mi *MetaItemInner) Name() (string, bool) {
	id, ok := mi.Ident()
	return id.Name, ok
}

// HasName reports whether the element is a meta item named name.
func (mi *MetaItemInner) HasName(name string) bool { return mi.Item != nil && mi.Item.HasName(name) }

// IsWord reports whether the element is a word meta item.
func (mi *MetaItemInner) IsWord() bool { return mi.Item != nil && mi.Item.IsWord() }

// MetaItemList returns the list of a list meta item element.
func (mi *MetaItemInner) MetaItemList() ([]MetaItemInner, bool) {
	if mi.Item == nil {
		return nil, false
	}
	return mi.Item.MetaItemList()
}

// ValueStr returns the string of a `name = "value"` element.
func (mi *MetaItemInner) ValueStr() (string, bool) {
	if mi.Item == nil {
		return "", false
	}
	return mi.Item.ValueStr()
}

// BooleanLiteral returns the value of a `true`/`false` literal element.
func (mi *MetaItemInner) BooleanLiteral() (bool, bool) {
	if mi.Lit != nil && mi.Lit.Kind.Kind == LvBool {
		return mi.Lit.Kind.Bool, true
	}
	return false, false
}

// SingletonLitList returns `foo` and `lit` for an element `foo(lit)`.
func (mi *MetaItemInner) SingletonLitList() (string, *MetaItemLit, bool) {
	if mi.Item == nil {
		return "", nil, false
	}
	l, ok := mi.Item.MetaItemList()
	if !ok || len(l) != 1 || l[0].Lit == nil {
		return "", nil, false
	}
	name, ok := mi.Item.Name()
	if !ok {
		return "", nil, false
	}
	return name, l[0].Lit, true
}

// MetaItemListFromTokens parses a comma-separated meta item list (rustc's
// `MetaItemKind::list_from_tokens`). It is false if the tokens are not in
// meta item form.
func MetaItemListFromTokens(ts TokenStream) ([]MetaItemInner, bool) {
	c := NewTreeCursor(ts)
	var out []MetaItemInner
	for c.Peek() != nil {
		item, ok := metaItemInnerFromTokens(&c)
		if !ok {
			return nil, false
		}
		out = append(out, item)
		switch tt := c.Next(); {
		case tt == nil:
		case tt.Group == nil && tt.Token.Kind == TokComma:
		default:
			return nil, false
		}
	}
	return out, true
}

func metaItemInnerFromTokens(c *TreeCursor) (MetaItemInner, bool) {
	if tt := c.Peek(); tt != nil {
		if tt.Group == nil {
			if lit, ok := MetaItemLitFromToken(tt.Token); ok {
				c.Next()
				return MetaItemInner{Lit: &lit}, true
			}
		} else if tt.Group.Delim.Kind == DelimInvisible {
			c.Next()
			inner := NewTreeCursor(tt.Group.Stream)
			return metaItemInnerFromTokens(&inner)
		}
	}
	m, ok := metaItemFromTokens(c)
	if !ok {
		return MetaItemInner{}, false
	}
	return MetaItemInner{Item: m}, true
}

func metaItemFromTokens(c *TreeCursor) (*MetaItem, bool) {
	tt := c.Next()
	if tt == nil {
		return nil, false
	}
	var path Path
	switch {
	case tt.Group == nil && (tt.Token.Kind == TokIdent || tt.Token.Kind == TokPathSep):
		span := tt.Token.Span
		var segs []PathSegment
		if tt.Token.Kind == TokIdent {
			p := c.Peek()
			if p == nil || p.Group != nil || p.Token.Kind != TokPathSep {
				path = PathFromIdent(base.Ident{Name: tt.Token.str(), Span: span})
				break
			}
			c.Next()
			segs = []PathSegment{{Ident: base.Ident{Name: tt.Token.str(), Span: span}}}
		} else {
			segs = []PathSegment{PathRootSegment(span)}
		}
		for {
			n := c.Next()
			if n == nil || n.Group != nil || n.Token.Kind != TokIdent {
				return nil, false
			}
			segs = append(segs, PathSegment{Ident: base.Ident{Name: n.Token.str(), Span: n.Token.Span}})
			p := c.Peek()
			if p == nil || p.Group != nil || p.Token.Kind != TokPathSep {
				break
			}
			c.Next()
		}
		sp := span
		sp.Hi = segs[len(segs)-1].Ident.Span.Hi
		path = Path{Span: sp, Segments: segs}
	case tt.Group != nil && tt.Group.Delim.Kind == DelimInvisible && !tt.Group.Delim.Origin.ProcMacro &&
		(tt.Group.Delim.Origin.MetaVar.Tag == MetaVarMeta || tt.Group.Delim.Origin.MetaVar.Tag == MetaVarPath):
		base.Bugf("meta item from tokens: metavariable %s delimiter", tt.Group.Delim.Origin.MetaVar)
	default:
		return nil, false
	}
	var listClose base.Pos
	hasListClose := false
	if p := c.Peek(); p != nil {
		listClose, hasListClose = p.Span().Hi, true
	}
	kind, ok := metaItemKindFromTokens(c)
	if !ok {
		return nil, false
	}
	hi := path.Span.Hi
	switch kind.Kind {
	case MetaNameValue:
		hi = kind.Lit.Span.Hi
	case MetaList:
		if hasListClose {
			hi = listClose
		}
	}
	sp := path.Span
	sp.Hi = hi
	return &MetaItem{Path: path, Kind: kind, Span: sp}, true
}

func metaItemKindFromTokens(c *TreeCursor) (MetaItemKind, bool) {
	tt := c.Peek()
	switch {
	case tt == nil:
		return MetaItemKind{Kind: MetaWord}, true
	case tt.Group != nil && tt.Group.Delim.Kind == DelimParen:
		c.Next()
		l, ok := MetaItemListFromTokens(tt.Group.Stream)
		return MetaItemKind{Kind: MetaList, List: l}, ok
	case tt.Group != nil:
		return MetaItemKind{}, false
	case tt.Token.Kind == TokEq:
		c.Next()
		return metaNameValueFromTokens(c)
	}
	return MetaItemKind{Kind: MetaWord}, true
}

func metaNameValueFromTokens(c *TreeCursor) (MetaItemKind, bool) {
	tt := c.Next()
	switch {
	case tt == nil:
		return MetaItemKind{}, false
	case tt.Group != nil && tt.Group.Delim.Kind == DelimInvisible:
		inner := NewTreeCursor(tt.Group.Stream)
		return metaNameValueFromTokens(&inner)
	case tt.Group == nil:
		lit, ok := MetaItemLitFromToken(tt.Token)
		if !ok {
			return MetaItemKind{}, false
		}
		return MetaItemKind{Kind: MetaNameValue, Lit: lit}, true
	}
	return MetaItemKind{}, false
}

// FindAttrByName returns the first attribute named name.
func FindAttrByName(attrs []*Attribute, name string) *Attribute {
	for _, a := range attrs {
		if a.HasName(name) {
			return a
		}
	}
	return nil
}

// ContainsAttrName reports whether an attribute named name is present.
func ContainsAttrName(attrs []*Attribute, name string) bool {
	return FindAttrByName(attrs, name) != nil
}

// FirstAttrValueStrByName returns the value of the first `#[name = "v"]`.
func FirstAttrValueStrByName(attrs []*Attribute, name string) (string, bool) {
	if a := FindAttrByName(attrs, name); a != nil {
		return a.ValueStr()
	}
	return "", false
}

// ListContainsName reports whether a meta item list has an element named
// name.
func ListContainsName(items []MetaItemInner, name string) bool {
	for i := range items {
		if items[i].HasName(name) {
			return true
		}
	}
	return false
}

// MkDocComment returns a doc comment attribute.
func MkDocComment(g *AttrIdGenerator, kind CommentKind, style AttrStyle, data string, span base.Span) *Attribute {
	return &Attribute{Kind: AttrDocComment, DocKind: kind, Doc: data, ID: g.MkAttrId(), Style: style, Span: span}
}

// MkAttrFromItem returns a normal attribute; tokens are the full attribute
// tokens.
func MkAttrFromItem(g *AttrIdGenerator, item AttrItem, tokens TokenStream, style AttrStyle, span base.Span) *Attribute {
	return &Attribute{Kind: AttrNormal, Normal: &NormalAttr{Item: item, Tokens: tokens}, ID: g.MkAttrId(),
		Style: style, Span: span}
}

func mkAttrTokens(style AttrStyle, item TokenStream, span base.Span) TokenStream {
	var trees []TokenTree
	if style == AttrOuter {
		trees = append(trees, TokenJointHidden(NewToken(TokPound, span)))
	} else {
		trees = append(trees, TokenJoint(NewToken(TokPound, span)), TokenJointHidden(NewToken(TokBang, span)))
	}
	trees = append(trees, NewDelimitedTree(DelimSpanFromSingle(span),
		DelimSpacing{SpacingJointHidden, SpacingAlone}, Bracket, item))
	return NewTokenStream(trees)
}

// tokenFromASTIdent recovers an identifier token, raw if necessary.
func tokenFromASTIdent(id base.Ident, ed base.Edition) Token {
	k := IdentNormal
	if IsRawGuess(id.Name, ed) {
		k = IdentRaw
	}
	return NewIdentToken(id.Name, k, id.Span)
}

// MkAttrWord returns `#[name]`; ed is the edition used to decide whether
// name must be printed raw.
func MkAttrWord(g *AttrIdGenerator, style AttrStyle, name string, span base.Span, ed base.Edition) *Attribute {
	id := base.Ident{Name: name, Span: span}
	tokens := mkAttrTokens(style, NewTokenStream([]TokenTree{TokenAlone(tokenFromASTIdent(id, ed))}), span)
	return MkAttrFromItem(g, AttrItem{Path: PathFromIdent(id), Span: span}, tokens, style, span)
}

// MkAttrNestedWord returns `#[outer(inner)]`.
func MkAttrNestedWord(g *AttrIdGenerator, style AttrStyle, outer, inner string, span base.Span, ed base.Edition) *Attribute {
	innerTokens := NewTokenStream([]TokenTree{TokenAlone(tokenFromASTIdent(base.Ident{Name: inner, Span: span}, ed))})
	outerID := base.Ident{Name: outer, Span: span}
	args := AttrArgs{Kind: AttrArgsDelimited, Delim: DelimArgs{DSpan: DelimSpanFromSingle(span), Delim: Paren, Tokens: innerTokens}}
	tokens := mkAttrTokens(style, NewTokenStream([]TokenTree{
		TokenAlone(tokenFromASTIdent(outerID, ed)),
		NewDelimitedTree(DelimSpanFromSingle(span), DelimSpacing{SpacingJointHidden, SpacingAlone}, Paren, innerTokens),
	}), span)
	return MkAttrFromItem(g, AttrItem{Path: PathFromIdent(outerID), Args: args, Span: span}, tokens, style, span)
}

// MkAttrNameValueStr returns `#[name = "val"]`.
func MkAttrNameValueStr(g *AttrIdGenerator, style AttrStyle, name, val string, span base.Span, ed base.Edition) *Attribute {
	lit := Lit{Kind: LitStr, Symbol: EscapeStringSymbol(val)}
	expr := &Expr{Kind: &ExprLit{Lit: lit}, Span: span}
	id := base.Ident{Name: name, Span: span}
	tokens := mkAttrTokens(style, NewTokenStream([]TokenTree{
		TokenAlone(tokenFromASTIdent(id, ed)),
		TokenAlone(NewToken(TokEq, span)),
		TokenAlone(NewLitToken(lit, span)),
	}), span)
	args := AttrArgs{Kind: AttrArgsEq, EqSpan: span, Expr: expr}
	return MkAttrFromItem(g, AttrItem{Path: PathFromIdent(id), Args: args, Span: span}, tokens, style, span)
}
