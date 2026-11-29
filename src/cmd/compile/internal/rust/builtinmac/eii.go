package builtinmac

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports eii.rs: externally implementable items (`#[eii]`,
// `#[unsafe_eii]`, `#[eii_declaration]` and the shared implementation
// macro every EII declares).

// expandEiiAttr is `#[eii]` / `#[eii(name)]` (impl unsafe false) or
// `#[unsafe_eii]` (true) on a function or static without body/default:
//
//	#[eii] fn panic_handler();
//
// expands to (plus `const _: () = { #[panic_handler] fn .. }` for a
// default implementation)
//
//	unsafe extern "Rust" { #[rustc_eii_foreign_item] safe fn panic_handler(); }
//	#[rustc_macro_transparency = "semiopaque"]
//	#[rustc_builtin_macro(eii_shared_macro)]
//	#[eii_declaration(panic_handler)]
//	pub macro panic_handler { () => {} }
func expandEiiAttr(implUnsafe bool) AttrExpander {
	return func(cx *ExtCtxt, span base.Span, meta *syntax.MetaItem, orig Annotatable, _ bool) ([]Annotatable, error) {
		return eii(cx, span, meta, orig, implUnsafe)
	}
}

func eii(cx *ExtCtxt, eiiAttrSpan base.Span, meta *syntax.MetaItem, orig Annotatable, implUnsafe bool) ([]Annotatable, error) {
	eiiAttrSpan = cx.WithDefSiteCtxt(eiiAttrSpan)
	name := syntax.PathToString(&meta.Path, cx.spanEdition)
	var item *syntax.Item
	switch orig.Kind {
	case AnnItem:
		item = orig.Item
	case AnnStmt:
		if si, ok := orig.Stmt.Kind.(*syntax.StmtItem); ok {
			if _, ok := si.Item.Kind.(*syntax.Fn); ok {
				return nil, errorf(eiiAttrSpan.To(si.Item.Span), "`#[%s]` can only be used on functions inside a module", name)
			}
		}
		return nil, errorf(eiiAttrSpan, "`#[%s]` is only valid on functions and statics", name)
	default:
		return nil, errorf(eiiAttrSpan, "`#[%s]` is only valid on functions and statics", name)
	}

	var itemSpan base.Span
	var foreignItemName base.Ident
	switch k := item.Kind.(type) {
	case *syntax.Fn:
		itemSpan, foreignItemName = k.Sig.Span, k.Ident
		if k.EiiImpl != nil {
			return nil, errorf(eiiAttrSpan, "`#[%s]` cannot be both a declaration and an implementation", name)
		}
	case *syntax.StaticItem:
		if meta.IsWord() {
			return nil, errorf(eiiAttrSpan, "`#[%s]` requires the name as an explicit argument when used on a static", name)
		}
		if k.Mutability == syntax.MutMut {
			return nil, errorf(eiiAttrSpan, "`#[%s]` cannot be used on mutable statics", name)
		}
		itemSpan, foreignItemName = item.Span, k.Ident
		if k.EiiImpl != nil {
			return nil, errorf(eiiAttrSpan, "`#[%s]` cannot be both a declaration and an implementation", name)
		}
	default:
		return nil, errorf(eiiAttrSpan, "`#[%s]` is only valid on functions and statics", name)
	}

	attrs := make([]*syntax.Attribute, 0, len(item.Attrs))
	for _, a := range item.Attrs {
		if a.HasName("eii") {
			return nil, errorf(a.Span, "`#[%s]` can only be specified once", name)
		}
		attrs = append(attrs, a)
	}
	macroAttrs, foreignItemAttrs, err := eiiSplitAttrs(itemSpan, attrs)
	if err != nil {
		return nil, err
	}
	macroName, err := eiiNameForImplMacro(foreignItemName, meta, name)
	if err != nil {
		return nil, err
	}

	var out []Annotatable
	if def := eiiGenerateDefaultImpl(cx, item.Kind, implUnsafe, macroName, eiiAttrSpan, itemSpan, foreignItemName); def != nil {
		out = append(out, ItemAnnotatable(def))
	}
	out = append(out,
		ItemAnnotatable(eiiGenerateForeignItem(cx, eiiAttrSpan, itemSpan, item.Kind, item.Vis, foreignItemAttrs)),
		ItemAnnotatable(eiiGenerateMacro(cx, eiiAttrSpan, macroName, foreignItemName, implUnsafe, macroAttrs)))
	return out, nil
}

// eiiSplitAttrs distributes the declaration's attributes between the
// generated macro and the foreign item (rustc's `split_attrs`).
func eiiSplitAttrs(span base.Span, attrs []*syntax.Attribute) (macroAttrs, foreignAttrs []*syntax.Attribute, err error) {
	both := func(a *syntax.Attribute) {
		foreignAttrs = append(foreignAttrs, CloneAttribute(a))
		macroAttrs = append(macroAttrs, a)
	}
	for _, a := range attrs {
		switch a.Kind {
		case syntax.AttrSynthetic, syntax.AttrDocComment:
			both(a)
		case syntax.AttrNormal:
			n, _ := a.Normal.Item.Name()
			switch n {
			case "lang", "track_caller":
				foreignAttrs = append(foreignAttrs, a)
			case "deprecated", "stable", "unstable":
				both(a)
			default:
				return nil, nil, errorf(a.Span, "`#[%s]` is not supported on externally implementable items",
					syntax.PathToString(&a.Normal.Item.Path, nil))
			}
		default:
			base.Bugf("generated attribute on an EII declaration")
		}
	}
	return macroAttrs, foreignAttrs, nil
}

// eiiNameForImplMacro is the macro implementations use: the explicit
// `#[eii(name)]` or the declared item's name.
func eiiNameForImplMacro(itemIdent base.Ident, meta *syntax.MetaItem, name string) (base.Ident, error) {
	if meta.IsWord() {
		return itemIdent, nil
	}
	if l, ok := meta.MetaItemList(); ok && len(l) == 1 && l[0].Item != nil && len(l[0].Item.Path.Segments) == 1 {
		return l[0].Item.Path.Segments[0].Ident, nil
	}
	return base.Ident{}, errorf(meta.Span, "`#[%s]` expected no arguments or a single argument", name)
}

// eiiGenerateDefaultImpl wraps a declaration with a body (or a static with
// an initializer) as the default implementation:
// `const _: () = { #[self::name] <item> };` (the EiiImpl stands for the
// attribute).
func eiiGenerateDefaultImpl(cx *ExtCtxt, kind syntax.ItemKind, implUnsafe bool, macroName base.Ident,
	eiiAttrSpan, itemSpan base.Span, foreignItemName base.Ident) *syntax.Item {
	switch k := kind.(type) {
	case *syntax.Fn:
		if k.Body == nil && k.Lazy == nil {
			return nil
		}
	case *syntax.StaticItem:
		if k.Expr == nil && k.Lazy == nil {
			return nil
		}
	}
	safety := syntax.Safety{}
	if implUnsafe {
		safety = syntax.Safety{Kind: syntax.SafetyUnsafe, Span: eiiAttrSpan}
	}
	known := cx.Path(foreignItemName.Span, ident(syntax.KwSelfLower, foreignItemName.Span), foreignItemName)
	impl := &syntax.EiiImpl{
		InnerSpan:               macroName.Span,
		EiiMacroPath:            syntax.PathFromIdent(macroName),
		ImplSafety:              safety,
		Span:                    eiiAttrSpan,
		IsDefault:               true,
		KnownEiiMacroResolution: &known,
	}
	var k2 syntax.ItemKind
	switch k := kind.(type) {
	case *syntax.Fn:
		c := CloneItem(&syntax.Item{Kind: k}).Kind.(*syntax.Fn)
		c.EiiImpl = impl
		k2 = c
	case *syntax.StaticItem:
		c := CloneItem(&syntax.Item{Kind: k}).Kind.(*syntax.StaticItem)
		c.EiiImpl = impl
		k2 = c
	}
	stmt := cx.StmtItem(itemSpan, cx.Item(itemSpan, nil, k2))
	return cx.ItemConstUnderscore(itemSpan, cx.Block(itemSpan, []*syntax.Stmt{stmt}))
}

// eiiGenerateForeignItem builds
// `unsafe extern "abi" { #[rustc_eii_foreign_item] safe fn item(); }`.
func eiiGenerateForeignItem(cx *ExtCtxt, eiiAttrSpan, itemSpan base.Span, kind syntax.ItemKind,
	vis syntax.Visibility, attrs []*syntax.Attribute) *syntax.Item {
	attrs = append(attrs, cx.AttrWord("rustc_eii_foreign_item", eiiAttrSpan))
	abi := &syntax.StrLit{Symbol: "Rust", SymbolUnescaped: "Rust", Span: eiiAttrSpan}
	var fk syntax.ForeignItemKind
	switch k := kind.(type) {
	case *syntax.Fn:
		f := CloneItem(&syntax.Item{Kind: k}).Kind.(*syntax.Fn)
		switch f.Sig.Header.Ext.Kind {
		case syntax.ExternExplicit:
			lit := f.Sig.Header.Ext.Abi
			abi = &lit
		case syntax.ExternImplicit:
			abi = nil
		}
		f.Sig.Header.Ext = syntax.Extern{}
		f.Body, f.Lazy = nil, nil
		if f.Sig.Header.Safety.Kind == syntax.SafetyDefault {
			f.Sig.Header.Safety = syntax.Safety{Kind: syntax.SafetySafe, Span: f.Sig.Span}
		}
		fk = f
	case *syntax.StaticItem:
		s := CloneItem(&syntax.Item{Kind: k}).Kind.(*syntax.StaticItem)
		if s.Safety.Kind == syntax.SafetyDefault {
			s.Safety = syntax.Safety{Kind: syntax.SafetySafe, Span: s.Ident.Span}
		}
		s.Expr, s.Lazy = nil, nil
		fk = s
	}
	fi := &syntax.ForeignItem{Attrs: attrs, Span: itemSpan, Vis: cloneVisibility(vis), Kind: fk}
	return cx.Item(eiiAttrSpan, nil, &syntax.ForeignMod{
		ExternSpan: eiiAttrSpan,
		Safety:     syntax.Safety{Kind: syntax.SafetyUnsafe, Span: eiiAttrSpan},
		Abi:        abi,
		Items:      []*syntax.ForeignItem{fi},
	})
}

// cloneVisibility deep-copies a visibility.
func cloneVisibility(v syntax.Visibility) syntax.Visibility {
	if v.Path != nil {
		p := ClonePath(v.Path)
		v.Path = &p
	}
	return v
}

// eiiGenerateMacro builds the public stub macro implementations invoke:
// `#[rustc_macro_transparency = "semiopaque"]
// #[rustc_builtin_macro(eii_shared_macro)] pub macro name { () => {} }`
// with its EiiDecl pointing at the foreign item.
func eiiGenerateMacro(cx *ExtCtxt, span base.Span, macroName, foreignItemName base.Ident, implUnsafe bool,
	attrs []*syntax.Attribute) *syntax.Item {
	attrs = append(attrs,
		cx.AttrNameValueStr("rustc_macro_transparency", "semiopaque", span),
		cx.AttrNestedWord("rustc_builtin_macro", "eii_shared_macro", span))
	alone := syntax.DelimSpacing{Open: syntax.SpacingAlone, Close: syntax.SpacingAlone}
	body := syntax.NewTokenStream([]syntax.TokenTree{
		syntax.NewDelimitedTree(syntax.DelimSpanFromSingle(span), alone, syntax.Paren, syntax.TokenStream{}),
		syntax.TokenAlone(syntax.NewToken(syntax.TokFatArrow, span)),
		syntax.NewDelimitedTree(syntax.DelimSpanFromSingle(span), alone, syntax.Brace, syntax.TokenStream{}),
	})
	return &syntax.Item{
		Attrs: attrs,
		Span:  span,
		Vis:   syntax.Visibility{Span: span, Kind: syntax.VisPublic},
		Kind: &syntax.ItemMacroDef{Ident: macroName, Def: syntax.MacroDef{
			Body:           &syntax.DelimArgs{DSpan: syntax.DelimSpanFromSingle(span), Delim: syntax.Brace, Tokens: body},
			EiiDeclaration: &syntax.EiiDecl{ForeignItem: syntax.PathFromIdent(foreignItemName), ImplUnsafe: implUnsafe},
		}},
	}
}

// expandEiiDeclaration is `#[eii_declaration(path[, "unsafe"])]` on a macro
// definition: it records the foreign item the macro's implementations
// implement.
func expandEiiDeclaration(cx *ExtCtxt, span base.Span, meta *syntax.MetaItem, item Annotatable, _ bool) ([]Annotatable, error) {
	it, _ := annotatedItem(&item)
	var def *syntax.ItemMacroDef
	if it != nil {
		def, _ = it.Kind.(*syntax.ItemMacroDef)
	}
	if def == nil {
		return nil, errorf(span, "`#[eii_declaration(...)]` is only valid on macros")
	}
	l, ok := meta.MetaItemList()
	if !ok || len(l) > 2 || len(l) == 0 || l[0].Item == nil {
		return nil, errorf(meta.Span, "`#[eii_declaration(...)]` expects a list of one or two elements")
	}
	implUnsafe := false
	if len(l) == 2 {
		s, ok := "", false
		if l[1].Lit != nil {
			s, ok = l[1].Lit.Kind.AsStr()
		}
		if !ok || s != syntax.KwUnsafe {
			return nil, errorf(l[1].Span(), "expected this argument to be \"unsafe\"")
		}
		implUnsafe = true
	}
	def.Def.EiiDeclaration = &syntax.EiiDecl{ForeignItem: ClonePath(&l[0].Item.Path), ImplUnsafe: implUnsafe}
	return []Annotatable{item}, nil
}

// expandEiiSharedMacro is the expansion of every EII's macro used as an
// attribute on an implementation (`#[panic_handler] fn f(..)` or
// `#[my_eii(default)]`): it records the implementation on the item.
func expandEiiSharedMacro(cx *ExtCtxt, span base.Span, meta *syntax.MetaItem, item Annotatable, _ bool) ([]Annotatable, error) {
	name := syntax.PathToString(&meta.Path, cx.spanEdition)
	it, _ := annotatedItem(&item)
	var slot **syntax.EiiImpl
	if it != nil {
		switch k := it.Kind.(type) {
		case *syntax.Fn:
			slot = &k.EiiImpl
		case *syntax.StaticItem:
			slot = &k.EiiImpl
		}
	}
	if slot == nil {
		return nil, errorf(span, "`#[%s]` is only valid on functions and statics", name)
	}
	isDefault := false
	if !meta.IsWord() {
		l, ok := meta.MetaItemList()
		if !ok || len(l) != 1 || l[0].Item == nil || len(l[0].Item.Path.Segments) != 1 {
			return nil, errorf(meta.Span, "`#[%s]` expected no arguments or a single argument", name)
		}
		isDefault = l[0].Item.Path.Segments[0].Ident.Name == syntax.KwDefault
	}
	if *slot != nil {
		return nil, errorf(span, "multiple implementations through the same externally implementable item attribute")
	}
	*slot = &syntax.EiiImpl{
		InnerSpan:    meta.Path.Span,
		EiiMacroPath: ClonePath(&meta.Path),
		ImplSafety:   meta.Unsafety,
		Span:         span,
		IsDefault:    isDefault,
	}
	return []Annotatable{item}, nil
}
