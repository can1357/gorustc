package syntax

import (
	"cmd/compile/internal/rust/base"
)

// This file ports rustc_parse::parser::item.

func (p *Parser) parseCrateMod() *Crate {
	attrs, items, spans := p.parseModBody(TokEOF)
	return &Crate{Attrs: attrs, Items: items, Spans: spans}
}

// parseModBody parses inner attributes and items up to term (EOF or `}`),
// consuming term.
func (p *Parser) parseModBody(term TokenKind) ([]*Attribute, []*Item, ModSpans) {
	lo := p.token.Span
	attrs := p.parseInnerAttributes()
	postAttrLo := p.token.Span
	var items []*Item
	for {
		it := p.parseItem()
		if it == nil {
			break
		}
		items = append(items, it)
	}
	if !p.eat(term) {
		p.fail(p.token.Span, "expected item, found %s", p.tokenDescr())
	}
	return attrs, items, ModSpans{InnerSpan: lo.To(p.prevToken.Span), InjectUseSpan: shrinkLo(postAttrLo)}
}

var freeFnMode = fnParseMode{reqName: reqNameAlways, ctx: fnCtxFree, reqBody: true, allowConstParams: true}

func (p *Parser) parseItem() *Item { return p.parseItemWithMode(freeFnMode, true) }

func (p *Parser) parseItemWithMode(mode fnParseMode, constBlocks bool) *Item {
	aw := p.parseOuterAttrWrapper()
	it := p.parseItemCommon(aw, true, mode, constBlocks)
	if it == nil && len(aw.attrs) > 0 {
		last := aw.attrs[len(aw.attrs)-1]
		if last.Kind == AttrDocComment {
			p.fail(last.Span, "expected item after doc comment")
		}
		p.fail(last.Span, "expected item after attributes")
	}
	return it
}

// parseItemCommon parses an item after its outer attributes; nil when no
// item starts here (nothing consumed except a visibility error).
func (p *Parser) parseItemCommon(aw attrWrapper, macAllowed bool, mode fnParseMode, constBlocks bool) *Item {
	var nt *Item
	if p.eatMV(MetaVarItem, func() { nt = p.parseItem() }) {
		if nt == nil {
			p.fail(p.prevToken.Span, "expected an item")
		}
		if len(aw.attrs) > 0 {
			nt.Attrs = append(append([]*Attribute(nil), aw.attrs...), nt.Attrs...)
		}
		return nt
	}
	lo := p.token.Span
	vis := p.parseVisibility()
	def := p.parseDefaultness()
	attrs := aw.attrs
	kind := p.parseItemKind(&attrs, macAllowed, constBlocks, lo, &vis, &def, mode)
	if kind == nil {
		if vis.Kind != VisInherited {
			p.fail(vis.Span, "visibility must be followed by an item")
		}
		if def.Kind != DefaultnessImplicit {
			p.fail(def.Span, "`default`/`final` is not followed by an item")
		}
		return nil
	}
	if def.Kind != DefaultnessImplicit {
		p.fail(def.Span, "`default`/`final` is not allowed on %s", ItemDescr(kind))
	}
	sp := lo.To(p.prevToken.Span)
	return &Item{Attrs: attrs, Vis: vis, Kind: kind, Span: sp, Tokens: p.collectFrom(aw.start, sp)}
}

func (p *Parser) parseDefaultness() Defaultness {
	if p.checkKeyword(KwDefault) {
		if id, ok := p.lookAhead(1).NonRawIdent(); ok && id.Name != KwAs {
			p.bump()
			return Defaultness{Kind: DefaultnessDefault, Span: p.prevTokenUninterpolatedSpan()}
		}
	}
	if p.eatKeyword(KwFinal) {
		return Defaultness{Kind: DefaultnessFinal, Span: p.prevTokenUninterpolatedSpan()}
	}
	return Defaultness{}
}

func (p *Parser) takeDef(def *Defaultness) Defaultness {
	d := *def
	*def = Defaultness{}
	return d
}

func (p *Parser) parseItemKind(attrs *[]*Attribute, macAllowed, constBlocks bool, lo base.Span, vis *Visibility,
	def *Defaultness, mode fnParseMode) ItemKind {
	checkPub := def.Kind == DefaultnessImplicit
	switch {
	case !p.isUseClosure() && p.eatKeyword(KwUse):
		tree := p.parseUseTree()
		p.expectSemi()
		return &ItemUse{Tree: tree}
	case p.checkFnFrontMatter(checkPub):
		d := p.takeDef(def)
		f := p.parseFn(attrs, mode, lo)
		f.Defaultness = d
		return f
	case p.eatKeyword(KwExtern):
		if p.eatKeyword(KwCrate) {
			return p.parseItemExternCrate()
		}
		return p.parseItemForeignMod(attrs, Safety{})
	case p.isUnsafeForeignMod():
		s := p.parseSafety()
		p.expectKeyword(KwExtern)
		return p.parseItemForeignMod(attrs, s)
	}
	if s, ok := p.parseGlobalStaticFrontMatter(); ok {
		m := p.parseMutability()
		return p.parseStaticItem(s, m)
	}
	switch {
	case p.checkKeyword(KwTrait) || p.checkTraitFrontMatter():
		return p.parseItemTrait(attrs, lo)
	case p.checkImplFrontMatter(0):
		return p.parseItemImpl(attrs, p.takeDef(def), false)
	case constBlocks && p.checkInlineConst(0):
		p.expectKeyword(KwConst)
		cs := p.prevToken.Span
		blk := p.parseBlock()
		return &ConstBlockItem{Span: cs.To(blk.Span), Block: blk}
	}
	if c := p.parseConstness(); c.Yes {
		if p.token.IsKeyword(KwMut) || p.token.IsKeyword(KwLet) {
			p.fail(p.token.Span, "const globals cannot be mutable")
		}
		ci := p.parseConstItem()
		ci.Defaultness = p.takeDef(def)
		return ci
	}
	if rk, ok := p.isReuseItem(); ok {
		return p.parseItemDelegation(attrs, p.takeDef(def), rk)
	}
	switch {
	case p.checkKeyword(KwMod) || p.checkKeyword(KwUnsafe) && p.isKeywordAhead(1, KwMod):
		return p.parseItemMod(attrs)
	case p.eatKeyword(KwType):
		return p.parseTypeAlias(p.takeDef(def))
	case p.eatKeyword(KwEnum):
		return p.parseItemEnum()
	case p.eatKeyword(KwStruct):
		return p.parseItemStruct()
	case p.isKwFollowedByIdent(KwUnion):
		p.bump()
		return p.parseItemUnion()
	case p.eatKeyword(KwMacro):
		return p.parseItemDeclMacro()
	case p.isMacroRulesItem():
		return p.parseItemMacroRules(vis)
	case macAllowed && p.checkPath():
		if mode.ctx == fnCtxTrait && p.lookAhead(1).Kind == TokColon {
			p.fail(p.token.Span, "fields are not allowed in traits")
		}
		if p.isntMacroInvocation() {
			if vis.Kind != VisInherited {
				p.fail(p.token.Span, "missing keyword before item definition")
			}
			p.fail(p.token.Span, "expected item, found %s", p.tokenDescr())
		}
		return p.parseItemMacro(vis)
	}
	return nil
}

func (p *Parser) isntMacroInvocation() bool {
	if !p.checkIdent() {
		return false
	}
	k := p.lookAhead(1).Kind
	return k != TokBang && k != TokPathSep
}

// isPathStartItem reports whether a path-like start of a statement is an
// item.
func (p *Parser) isPathStartItem() bool {
	if p.isKwFollowedByIdent(KwUnion) {
		return true
	}
	if _, ok := p.isReuseItem(); ok {
		return true
	}
	return p.checkTraitFrontMatter() || p.token.IsKeyword(KwAsync) && p.isKeywordAhead(1, KwFn) ||
		p.isMacroRulesItem()
}

type reuseKind uint8

const (
	reusePath reuseKind = iota
	reuseImpl
)

func (p *Parser) isReuseItem() (reuseKind, bool) {
	if !p.token.IsKeyword(KwReuse) {
		return 0, false
	}
	t := p.lookAhead(1)
	if t.IsPathStart(p.tokEd(t)) && t.Kind != TokPathSep {
		return reusePath, true
	}
	if p.checkImplFrontMatter(1) {
		return reuseImpl, true
	}
	return 0, false
}

func (p *Parser) isUseClosure() bool {
	if !p.token.IsKeyword(KwUse) {
		return false
	}
	t := p.lookAhead(1)
	dist := 1
	if t.IsKeyword(KwMove) || t.IsKeyword(KwAsync) {
		dist = 2
	}
	k := p.lookAhead(dist).Kind
	return k == TokOr || k == TokOrOr
}

func (p *Parser) isUnsafeForeignMod() bool {
	if !p.token.IsKeyword(KwUnsafe) || !p.isKeywordAhead(1, KwExtern) {
		return false
	}
	n := 2
	if p.lookAhead(2).CanBeginStringLiteral() {
		n = 3
	}
	tt := p.cursor.LookAhead(n)
	return tt != nil && tt.Group != nil && tt.Group.Delim.Kind == DelimBrace
}

func (p *Parser) parseGlobalStaticFrontMatter() (Safety, bool) {
	var is bool
	if p.checkKeyword(KwStatic) {
		t := p.lookAhead(1)
		is = !(t.IsKeyword(KwMove) || t.IsKeyword(KwUse) || t.Kind == TokOr || t.Kind == TokOrOr)
	} else {
		is = (p.checkKeyword(KwUnsafe) || p.checkKeyword(KwSafe)) && p.lookAhead(1).IsKeyword(KwStatic)
	}
	if !is {
		return Safety{}, false
	}
	s := p.parseSafety()
	p.eatKeyword(KwStatic)
	return s, true
}

func (p *Parser) checkTraitFrontMatter() bool {
	suffixes := [][]string{
		{KwTrait}, {KwAuto, KwTrait}, {KwUnsafe, KwTrait}, {KwUnsafe, KwAuto, KwTrait},
		{KwConst, KwTrait}, {KwConst, KwAuto, KwTrait}, {KwConst, KwUnsafe, KwTrait},
		{KwConst, KwUnsafe, KwAuto, KwTrait},
	}
	matchAt := func(off int) bool {
		for _, s := range suffixes {
			ok := true
			for i, kw := range s {
				if !p.isKeywordAhead(off+i, kw) {
					ok = false
					break
				}
			}
			if ok {
				return true
			}
		}
		return false
	}
	if p.checkKeyword(KwImpl) && p.lookAhead(1).Kind == TokOpenParen {
		if p.isKeywordAhead(2, KwIn) {
			return true
		}
		return p.isKeywordAhead(2, KwCrate, KwSelfLower, KwSuper) && p.lookAhead(3).Kind == TokCloseParen && matchAt(4)
	}
	return matchAt(0)
}

func (p *Parser) checkImplFrontMatter(la int) bool {
	if la == 0 && p.checkKeyword(KwImpl) {
		return true
	}
	i := 0
	for ; i < 2; i++ {
		t := p.lookAhead(i + la)
		if t.IsKeyword(KwImpl) {
			return true
		}
		if !t.IsKeyword(KwConst) && !t.IsKeyword(KwUnsafe) {
			return false
		}
	}
	return p.isKeywordAhead(i+la, KwImpl)
}

func (p *Parser) isMacroRulesItem() bool {
	if !p.checkKeyword(KwMacroRules) {
		return false
	}
	if p.lookAhead(1).Kind == TokBang && p.lookAhead(2).IsIdent() {
		return true
	}
	if p.lookAhead(1).IsIdent() {
		p.fail(p.token.Span, "expected `!` after `macro_rules`")
	}
	return false
}

func (p *Parser) parseItemMacro(vis *Visibility) ItemKind {
	path := p.parsePath(PathStyleMod)
	p.expect(TokBang)
	args := p.parseDelimArgs()
	p.eatSemiForMacroIfNeeded(args)
	if vis.Kind != VisInherited {
		p.fail(vis.Span, "can't qualify macro invocation with `pub`")
	}
	return &MacCall{Path: path, Args: args}
}

func (p *Parser) eatSemiForMacroIfNeeded(args *DelimArgs) {
	if args.NeedSemicolon() && !p.eat(TokSemi) {
		p.fail(args.DSpan.Entire(), "macros that expand to items must be delimited with braces or followed by a semicolon")
	}
}

func (p *Parser) parseUseTree() UseTree {
	lo := p.token.Span
	tree := UseTree{Prefix: Path{Span: shrinkLo(lo)}}
	if p.check(TokOpenBrace) || p.check(TokStar) || p.isImportCoupler() {
		if p.eat(TokPathSep) {
			tree.Prefix.Segments = append(tree.Prefix.Segments, PathRootSegment(shrinkLo(lo)))
		}
		p.parseUseTreeGlobOrNested(&tree)
		return tree
	}
	tree.Prefix = p.parsePath(PathStyleMod)
	if p.eat(TokPathSep) {
		p.parseUseTreeGlobOrNested(&tree)
		return tree
	}
	tree.Kind = UseTreeSimple
	if p.eatKeyword(KwAs) {
		tree.Rename = p.parseIdentOrUnderscore()
	}
	return tree
}

func (p *Parser) parseUseTreeGlobOrNested(t *UseTree) {
	if p.eat(TokStar) {
		t.Kind = UseTreeGlob
		t.GlobSpan = p.prevToken.Span
		return
	}
	lo := p.token.Span
	t.Kind = UseTreeNested
	t.Nested = []UseTreeAndId{}
	p.parseDelimCommaSeq(TokOpenBrace, TokCloseBrace, func() {
		if attrs := p.parseOuterAttributes(); len(attrs) > 0 {
			p.fail(attrs[0].Span, "attributes cannot be applied to use trees")
		}
		t.Nested = append(t.Nested, UseTreeAndId{Tree: p.parseUseTree()})
	})
	t.NestedSpan = lo.To(p.prevToken.Span)
}

func (p *Parser) parseIdentOrUnderscore() base.Ident {
	if id, ok := p.token.NonRawIdent(); ok && id.Name == KwUnderscore {
		p.bump()
		return id
	}
	return p.parseIdent()
}

func (p *Parser) parseItemExternCrate() ItemKind {
	var orig base.Ident
	if p.token.IsKeyword(KwSelfLower) {
		orig = p.parsePathSegmentIdent()
	} else {
		orig = p.parseIdent()
	}
	if p.token.Kind == TokMinus {
		p.fail(p.token.Span, "crate name using dashes are not valid in `extern crate` statements")
	}
	k := &ItemExternCrate{Ident: orig}
	if p.eatKeyword(KwAs) {
		k.OrigName = orig.Name
		k.Ident = p.parseIdentOrUnderscore()
	}
	p.expectSemi()
	return k
}

func (p *Parser) parseItemForeignMod(attrs *[]*Attribute, safety Safety) ItemKind {
	externSpan := p.prevTokenUninterpolatedSpan()
	var abi *StrLit
	if s, ok := p.parseStrLit(); ok {
		abi = &s
	}
	fm := &ForeignMod{ExternSpan: externSpan, Safety: safety, Abi: abi}
	fm.Items = []*ForeignItem{}
	p.parseItemList(attrs, func() {
		if it := p.parseForeignItem(); it != nil {
			fm.Items = append(fm.Items, it)
		}
	})
	return fm
}

// parseItemList parses `{ inner-attrs items }`; each call of one consumes
// one item or fails.
func (p *Parser) parseItemList(attrs *[]*Attribute, one func()) {
	p.expect(TokOpenBrace)
	*attrs = append(*attrs, p.parseInnerAttributes()...)
	for !p.eat(TokCloseBrace) {
		if p.token.Kind == TokEOF {
			p.unexpected()
		}
		one()
	}
}

var (
	implFnMode    = fnParseMode{reqName: reqNameAlways, ctx: fnCtxImpl, reqBody: true, allowConstParams: true}
	traitFnMode   = fnParseMode{reqName: reqNameTrait, ctx: fnCtxTrait, reqBody: false, allowConstParams: true}
	foreignFnMode = fnParseMode{reqName: reqNameForeign, ctx: fnCtxFree, reqBody: false}
)

func (p *Parser) parseImplItem() *AssocItem  { return p.parseAssocItem(implFnMode) }
func (p *Parser) parseTraitItem() *AssocItem { return p.parseAssocItem(traitFnMode) }

func (p *Parser) parseAssocItem(mode fnParseMode) *AssocItem {
	it := p.parseItemWithMode(mode, true)
	if it == nil {
		p.fail(p.token.Span, "non-item in item list")
	}
	var k AssocItemKind
	switch ik := it.Kind.(type) {
	case *ConstItem:
		k = ik
	case *Fn:
		k = ik
	case *TyAlias:
		k = ik
	case *MacCall:
		k = ik
	case *Delegation:
		k = ik
	case *DelegationMac:
		k = ik
	default:
		p.fail(it.Span, "%s is not supported in `trait`s or `impl`s", ItemDescr(it.Kind))
	}
	return &AssocItem{Attrs: it.Attrs, Span: it.Span, Vis: it.Vis, Kind: k, Tokens: it.Tokens}
}

func (p *Parser) parseForeignItem() *ForeignItem {
	it := p.parseItemWithMode(foreignFnMode, true)
	if it == nil {
		p.fail(p.token.Span, "non-item in item list")
	}
	var k ForeignItemKind
	switch ik := it.Kind.(type) {
	case *StaticItem:
		k = ik
	case *Fn:
		k = ik
	case *TyAlias:
		k = ik
	case *MacCall:
		k = ik
	default:
		p.fail(it.Span, "%s is not supported in `extern` blocks", ItemDescr(it.Kind))
	}
	return &ForeignItem{Attrs: it.Attrs, Span: it.Span, Vis: it.Vis, Kind: k, Tokens: it.Tokens}
}

func (p *Parser) parseStaticItem(safety Safety, m Mutability) ItemKind {
	ident := p.parseIdent()
	if p.token.Kind == TokLt {
		p.fail(p.token.Span, "static items may not have generic parameters")
	}
	if !p.eat(TokColon) || p.check(TokEq) || p.check(TokSemi) {
		p.fail(p.token.Span, "missing type for `static` item")
	}
	ty := p.parseTy()
	var e *Expr
	var lazy *LazyBody
	if p.eat(TokEq) {
		if p.skeleton {
			lazy = p.skipInitializer(false)
			if lazy.Prescan.Class == BodyEager {
				e, lazy = p.forceNowExpr(lazy.ParseExpr(p.sess)), nil
			}
		} else {
			e = p.parseExpr()
		}
	}
	p.expectSemi()
	return &StaticItem{Ident: ident, Ty: ty, Safety: safety, Mutability: m, Expr: e, Lazy: lazy}
}

func (p *Parser) parseConstItem() *ConstItem {
	ident := p.parseIdentOrUnderscore()
	g := p.parseGenerics()
	if !p.eat(TokColon) || p.check(TokEq) || p.check(TokSemi) || p.checkKeyword(KwWhere) {
		p.fail(p.token.Span, "missing type for `const` item")
	}
	ty := p.parseTy()
	before := p.parseWhereClause()
	var rhs *Expr
	var lazy *LazyBody
	if p.eat(TokEq) {
		if p.skeleton {
			lazy = p.skipInitializer(true)
			if lazy.Prescan.Class == BodyEager {
				rhs, lazy = p.forceNowExpr(lazy.ParseExpr(p.sess)), nil
			}
		} else {
			rhs = p.parseExpr()
		}
	}
	after := p.parseWhereClause()
	if before.HasWhereToken && (rhs != nil || lazy != nil) {
		p.fail(before.Span, "where clauses are not allowed before const item bodies")
	}
	wc := WhereClause{HasWhereToken: before.HasWhereToken || after.HasWhereToken,
		Predicates: append(before.Predicates, after.Predicates...), Span: before.Span}
	if after.HasWhereToken {
		wc.Span = after.Span
	}
	g.WhereClause = wc
	p.expectSemi()
	return &ConstItem{Ident: ident, Generics: g, Ty: ty, Body: rhs, Lazy: lazy}
}

func (p *Parser) parseItemMod(attrs *[]*Attribute) ItemKind {
	safety := p.parseSafety()
	p.expectKeyword(KwMod)
	m := &ItemMod{Safety: safety, Ident: p.parseIdent()}
	if p.eat(TokSemi) {
		return m
	}
	p.expect(TokOpenBrace)
	inner, items, spans := p.parseModBody(TokCloseBrace)
	*attrs = append(*attrs, inner...)
	m.Loaded, m.Inline, m.Items, m.Spans = true, true, items, spans
	return m
}

func (p *Parser) parseTypeAlias(def Defaultness) ItemKind {
	ta := &TyAlias{Defaultness: def, Ident: p.parseIdent()}
	ta.Generics = p.parseGenerics()
	if p.eat(TokColon) {
		ta.Bounds = p.parseGenericBounds()
	}
	ta.Generics.WhereClause = p.parseWhereClause()
	if p.eat(TokEq) {
		ta.Ty = p.parseTy()
	}
	ta.AfterWhereClause = p.parseWhereClause()
	p.expectSemi()
	return ta
}

func (p *Parser) parseFn(attrs *[]*Attribute, mode fnParseMode, sigLo base.Span) *Fn {
	h := p.parseFnFrontMatter(false)
	f := &Fn{Ident: p.parseIdent()}
	f.Generics = p.parseGenerics()
	decl := p.parseFnDecl(&mode, true)
	f.Contract = p.parseContract()
	f.Generics.WhereClause = p.parseWhereClause()
	sigHi := p.prevToken.Span
	switch {
	case p.token.Kind == TokSemi:
		p.bump()
		sigHi = p.prevToken.Span
	case p.skeleton && p.check(TokOpenBrace):
		lazy, inner := p.skipFnBody()
		*attrs = append(*attrs, inner...)
		if lazy.Prescan.Class == BodyEager {
			f.Body = p.forceNow(lazy.Parse(p.sess))
		} else {
			f.Lazy = lazy
		}
	case p.check(TokOpenBrace) || p.token.IsMetaVarBlock():
		inner, body := p.parseBlockCommon(p.token.Span, BlockDefault)
		*attrs = append(*attrs, inner...)
		f.Body = body
	default:
		p.fail(p.token.Span, "expected one of `;` or `{`, found %s", p.tokenDescr())
	}
	f.Sig = FnSig{Header: h, Decl: decl, Span: sigLo.To(sigHi)}
	return f
}

func (p *Parser) parsePolarity() ImplPolarity {
	if p.check(TokBang) {
		t := p.lookAhead(1)
		if t.CanBeginType(p.tokEd(t)) {
			p.bump()
			return ImplPolarity{Negative: true, Span: p.prevToken.Span}
		}
	}
	return ImplPolarity{}
}

func (p *Parser) parseItemImpl(attrs *[]*Attribute, def Defaultness, isReuse bool) ItemKind {
	constness := p.parseConstness()
	safety := p.parseSafety()
	p.expectKeyword(KwImpl)
	var g Generics
	if p.chooseGenericsOverQPath(0) {
		g = p.parseGenerics()
	} else {
		g.Span = shrinkHi(p.prevToken.Span)
	}
	if p.edition(p.tokenUninterpolatedSpan()) >= base.Edition2018 && p.token.IsKeyword(KwAsync) ||
		p.isKwFollowedByIdent(KwAsync) {
		p.fail(p.token.Span, "`async` trait implementations are unsupported")
	}
	polarity := p.parsePolarity()
	if p.token.IsKeyword(KwFor) && p.lookAhead(1).Kind != TokLt {
		p.fail(p.token.Span, "missing trait in a trait impl")
	}
	tyFirst := p.parseTy()
	hasFor := p.eatKeyword(KwFor)
	var tySecond *Ty
	if p.token.Kind == TokDotDot {
		p.fail(p.token.Span, "`impl Trait for .. {}` is an obsolete syntax")
	} else if hasFor || p.checkType() {
		tySecond = p.parseTy()
	}
	g.WhereClause = p.parseWhereClause()
	im := &Impl{Generics: g, Constness: constness}
	if !isReuse {
		im.Items = []*AssocItem{}
		p.parseItemList(attrs, func() { im.Items = append(im.Items, p.parseImplItem()) })
	}
	if tySecond != nil {
		if !hasFor {
			p.fail(tySecond.Span, "missing `for` in a trait impl")
		}
		tp, ok := tyFirst.Kind.(*TyPath)
		if !ok || tp.QSelf != nil {
			p.fail(tyFirst.Span, "expected a trait, found type")
		}
		im.OfTrait = &TraitImplHeader{Defaultness: def, Safety: safety, Polarity: polarity,
			TraitRef: TraitRef{Path: tp.Path, RefID: tyFirst.ID}}
		im.SelfTy = tySecond
	} else {
		if safety.Kind == SafetyUnsafe || polarity.Negative || def.Kind == DefaultnessDefault {
			p.fail(tyFirst.Span, "inherent impls cannot be unsafe, negative or default")
		}
		im.SelfTy = tyFirst
	}
	return im
}

func (p *Parser) parseDelegationBody() *Block {
	if p.check(TokOpenBrace) {
		return p.parseBlock()
	}
	p.expect(TokSemi)
	return nil
}

func (p *Parser) parseItemDelegation(attrs *[]*Attribute, def Defaultness, k reuseKind) ItemKind {
	sp := p.token.Span
	p.expectKeyword(KwReuse)
	if k == reuseImpl {
		ik := p.parseItemImpl(attrs, def, true)
		im := ik.(*Impl)
		if im.OfTrait == nil {
			p.fail(sp.To(p.prevToken.Span), "only trait impls can be reused")
		}
		body := p.parseDelegationBody()
		whole := sp.To(p.prevToken.Span)
		im.Items = append(im.Items, &AssocItem{Span: whole, Vis: Visibility{Span: whole},
			Kind: &DelegationMac{Prefix: im.OfTrait.TraitRef.Path, Glob: true, GlobSpan: whole, Body: body}})
		return im
	}
	if def.Kind != DefaultnessImplicit {
		p.fail(def.Span, "`default` is not allowed on delegations")
	}
	var q *QSelf
	var path Path
	if p.token.IsQPathStart() {
		q, path = p.parseQPath(PathStyleExpr)
	} else {
		path = p.parsePath(PathStyleExpr)
	}
	rename := func() base.Ident {
		if p.eatKeyword(KwAs) {
			return p.parseIdent()
		}
		return base.Ident{}
	}
	if p.eat(TokPathSep) {
		dm := &DelegationMac{QSelf: q, Prefix: path}
		if p.eat(TokStar) {
			dm.Glob, dm.GlobSpan = true, p.prevToken.Span
		} else {
			dm.Suffixes = []DelegationSuffix{}
			p.parseDelimCommaSeq(TokOpenBrace, TokCloseBrace, func() {
				id := p.parsePathSegmentIdent()
				dm.Suffixes = append(dm.Suffixes, DelegationSuffix{Ident: id, Rename: rename()})
			})
		}
		dm.Body = p.parseDelegationBody()
		return dm
	}
	r := rename()
	ident := r
	if ident.Name == "" {
		ident = path.Segments[len(path.Segments)-1].Ident
	}
	return &Delegation{QSelf: q, Path: path, Ident: ident, Rename: r, Body: p.parseDelegationBody()}
}

func (p *Parser) parseItemTrait(attrs *[]*Attribute, lo base.Span) ItemKind {
	ir := p.parseImplRestriction()
	constness := p.parseConstness()
	safety := p.parseSafety()
	isAuto := p.eatKeyword(KwAuto)
	p.expectKeyword(KwTrait)
	ident := p.parseIdent()
	g := p.parseGenerics()
	hadColon := p.eat(TokColon)
	var bounds []GenericBound
	if hadColon {
		bounds = p.parseGenericBounds()
	}
	if p.eat(TokEq) {
		if hadColon {
			p.fail(p.prevToken.Span, "bounds are not allowed on trait aliases")
		}
		bounds = p.parseGenericBounds()
		g.WhereClause = p.parseWhereClause()
		p.expectSemi()
		if isAuto || safety.Kind == SafetyUnsafe || ir.Kind.Restricted {
			p.fail(lo, "trait aliases cannot be `auto`, `unsafe` or impl-restricted")
		}
		return &TraitAlias{Constness: constness, Ident: ident, Generics: g, Bounds: bounds}
	}
	g.WhereClause = p.parseWhereClause()
	t := &Trait{ImplRestriction: ir, Constness: constness, Safety: safety, IsAuto: isAuto, Ident: ident,
		Generics: g, Bounds: bounds, Items: []*AssocItem{}}
	p.parseItemList(attrs, func() { t.Items = append(t.Items, p.parseTraitItem()) })
	return t
}

func (p *Parser) parseItemEnum() ItemKind {
	if p.token.IsKeyword(KwStruct) {
		p.fail(p.token.Span, "`enum` and `struct` are mutually exclusive")
	}
	e := &ItemEnum{Ident: p.parseIdent()}
	e.Generics = p.parseGenerics()
	e.Generics.WhereClause = p.parseWhereClause()
	e.Def.Variants = []*Variant{}
	p.parseDelimCommaSeq(TokOpenBrace, TokCloseBrace, func() {
		if attrs := p.parseInnerAttributes(); len(attrs) > 0 {
			p.fail(attrs[0].Span, "an inner attribute is not permitted in this context")
		}
		e.Def.Variants = append(e.Def.Variants, p.parseEnumVariant())
	})
	return e
}

func (p *Parser) recoverNestedAdtItem() {
	if (p.token.IsKeyword(KwEnum) || p.token.IsKeyword(KwStruct) || p.token.IsKeyword(KwUnion)) && p.lookAhead(1).IsIdent() {
		p.fail(p.token.Span, "`%s` definition cannot be nested inside another type", p.token.str())
	}
}

func (p *Parser) parseEnumVariant() *Variant {
	start := p.startCollect()
	attrs := p.parseOuterAttributes()
	vlo := p.token.Span
	vis := p.parseVisibility()
	p.recoverNestedAdtItem()
	ident := p.parseFieldIdent("enum")
	if p.token.Kind == TokBang {
		p.fail(p.token.Span, "macros cannot expand to enum variants")
	}
	v := &Variant{Attrs: attrs, Vis: vis, Ident: ident}
	switch {
	case p.check(TokOpenBrace):
		v.Data = VariantData{Kind: VariantStruct, Fields: p.parseRecordStructBody("struct")}
	case p.check(TokOpenParen):
		v.Data = VariantData{Kind: VariantTuple, Fields: p.parseTupleStructBody()}
	default:
		v.Data = VariantData{Kind: VariantUnit}
	}
	if p.eat(TokEq) {
		v.DisrExpr = p.parseExprAnonConst()
	}
	v.Span = vlo.To(p.prevToken.Span)
	v.Tokens = p.collectFromTrailing(start, v.Span, p.token.Kind == TokComma)
	return v
}

func (p *Parser) parseItemStruct() ItemKind {
	s := &ItemStruct{Ident: p.parseIdent()}
	s.Generics = p.parseGenerics()
	switch {
	case p.token.IsKeyword(KwWhere):
		s.Generics.WhereClause = p.parseWhereClause()
		if p.eat(TokSemi) {
			s.Data = VariantData{Kind: VariantUnit}
		} else {
			s.Data = VariantData{Kind: VariantStruct, Fields: p.parseRecordStructBody("struct")}
		}
	case p.eat(TokSemi):
		s.Data = VariantData{Kind: VariantUnit}
	case p.token.Kind == TokOpenBrace:
		s.Data = VariantData{Kind: VariantStruct, Fields: p.parseRecordStructBody("struct")}
	case p.token.Kind == TokOpenParen:
		s.Data = VariantData{Kind: VariantTuple, Fields: p.parseTupleStructBody()}
		s.Generics.WhereClause = p.parseWhereClause()
		p.expectSemi()
	default:
		p.fail(p.token.Span, "expected `where`, `{`, `(`, or `;` after struct name, found %s", p.tokenDescr())
	}
	return s
}

func (p *Parser) parseItemUnion() ItemKind {
	u := &ItemUnion{Ident: p.parseIdent()}
	u.Generics = p.parseGenerics()
	if p.token.IsKeyword(KwWhere) {
		u.Generics.WhereClause = p.parseWhereClause()
	} else if p.token.Kind != TokOpenBrace {
		p.fail(p.token.Span, "expected `where` or `{` after union name, found %s", p.tokenDescr())
	}
	u.Data = VariantData{Kind: VariantStruct, Fields: p.parseRecordStructBody("union")}
	return u
}

func (p *Parser) parseRecordStructBody(adt string) []*FieldDef {
	if !p.eat(TokOpenBrace) {
		p.fail(p.token.Span, "expected `{` after struct name, found %s", p.tokenDescr())
	}
	fields := []*FieldDef{}
	for p.token.Kind != TokCloseBrace {
		if attrs := p.parseInnerAttributes(); len(attrs) > 0 {
			p.fail(attrs[0].Span, "an inner attribute is not permitted in this context")
		}
		fields = append(fields, p.parseFieldDef(adt))
	}
	p.expect(TokCloseBrace)
	return fields
}

func fieldDefExtras(s Safety, mr MutRestriction, def *AnonConst) *FieldDefExtras {
	if s.Kind == SafetyDefault && !mr.Kind.Restricted && def == nil {
		return nil
	}
	return &FieldDefExtras{Safety: s, MutRestriction: mr, Default: def}
}

func (p *Parser) parseTupleStructBody() []*FieldDef {
	fields := []*FieldDef{}
	p.parseParenCommaSeq(func() {
		start := p.startCollect()
		attrs := p.parseOuterAttributes()
		lo := p.token.Span
		vis := p.parseVisibility()
		mr := p.parseMutRestriction()
		ty := p.parseTy()
		var def *AnonConst
		if p.eat(TokEq) {
			def = p.parseExprAnonConst()
		}
		f := &FieldDef{Attrs: attrs, Span: lo.To(ty.Span), Vis: vis, Extras: fieldDefExtras(Safety{}, mr, def), Ty: ty}
		f.Tokens = p.collectFromTrailing(start, f.Span, p.token.Kind == TokComma)
		fields = append(fields, f)
	})
	return fields
}

func (p *Parser) parseFieldDef(adt string) *FieldDef {
	start := p.startCollect()
	attrs := p.parseOuterAttributes()
	lo := p.token.Span
	vis := p.parseVisibility()
	mr := p.parseMutRestriction()
	var safety Safety
	if p.eatKeyword(KwUnsafe) {
		safety = Safety{Kind: SafetyUnsafe, Span: p.prevToken.Span}
	}
	name := p.parseFieldIdent(adt)
	if p.token.Kind == TokBang {
		p.fail(p.token.Span, "macros cannot expand to %s fields", adt)
	}
	p.expect(TokColon)
	ty := p.parseTy()
	if p.token.Kind == TokColon && p.lookAhead(1).Kind != TokColon {
		p.fail(p.token.Span, "found single colon in a struct field type path")
	}
	var def *AnonConst
	if p.eat(TokEq) {
		def = p.parseExprAnonConst()
	}
	f := &FieldDef{Attrs: attrs, Span: lo.To(p.prevToken.Span), Vis: vis, Extras: fieldDefExtras(safety, mr, def),
		Ident: name, Ty: ty}
	switch p.token.Kind {
	case TokComma:
		p.bump()
	case TokCloseBrace:
	default:
		p.fail(p.token.Span, "expected `,`, or `}`, found %s", p.tokenDescr())
	}
	f.Tokens = p.collectFrom(start, f.Span)
	return f
}

func (p *Parser) parseFieldIdent(adt string) base.Ident {
	id, kind, ok := p.token.Ident()
	if !ok {
		p.fail(p.token.Span, "expected identifier, found %s", p.tokenDescr())
	}
	if identOfKindIsReserved(id.Name, kind, p.ed()) && !(id.Name == KwUnderscore && adt == "enum") {
		p.fail(id.Span, "expected identifier, found keyword `%s`", id.Name)
	}
	p.bump()
	return id
}

func (p *Parser) parseItemDeclMacro() ItemKind {
	ident := p.parseIdent()
	var body *DelimArgs
	switch {
	case p.check(TokOpenBrace):
		body = p.parseDelimArgs()
	case p.check(TokOpenParen):
		params := p.parseTokenTree()
		psp := params.Span()
		if !p.check(TokOpenBrace) {
			p.unexpected()
		}
		b := p.parseTokenTree()
		bsp := b.Span()
		between := base.Span{Lo: psp.Hi, Hi: bsp.Lo, Ctxt: psp.Ctxt}
		arrow := TokenAlone(NewToken(TokFatArrow, between))
		body = &DelimArgs{DSpan: DelimSpan{Open: shrinkLo(psp), Close: shrinkHi(bsp)}, Delim: Brace,
			Tokens: NewTokenStream([]TokenTree{params, arrow, b})}
	default:
		p.unexpected()
	}
	return &ItemMacroDef{Ident: ident, Def: MacroDef{Body: body}}
}

func (p *Parser) parseItemMacroRules(vis *Visibility) ItemKind {
	p.expectKeyword(KwMacroRules)
	p.expect(TokBang)
	ident := p.parseIdent()
	if p.token.Kind == TokBang {
		p.fail(p.token.Span, "macro names aren't followed by a `!`")
	}
	body := p.parseDelimArgs()
	p.eatSemiForMacroIfNeeded(body)
	if vis.Kind != VisInherited {
		p.fail(vis.Span, "can't qualify macro_rules invocation with `pub`")
	}
	return &ItemMacroDef{Ident: ident, Def: MacroDef{Body: body, MacroRules: true}}
}

// ParseTestBinderConstraints parses the content of rustc's internal
// `test_binder_constraints!` (starting at `impl`).
func (p *Parser) ParseTestBinderConstraints() (t *TestBinderConstraints, err error) {
	defer p.catch(&err)
	p.expectKeyword(KwImpl)
	g := p.parseGenerics()
	g.WhereClause = p.parseWhereClause()
	body := p.parseTestBinderBody()
	return &TestBinderConstraints{Generics: g, Body: &body}, nil
}

func (p *Parser) isNormalIdent(name string) bool {
	return p.token.Kind == TokIdent && p.token.IdentKind() == IdentNormal && p.token.str() == name
}

func (p *Parser) parseTestBinderBody() TestBinderBody {
	var body TestBinderBody
	sp := p.token.Span
	p.parseDelimCommaSeq(TokOpenBrace, TokCloseBrace, func() {
		switch {
		case p.isNormalIdent("predicates"):
			p.bump()
			for _, pr := range p.parseWherePredicatesList() {
				body.Items = append(body.Items, TestBinderItem{Kind: TestBinderItemPredicate, Predicate: pr})
			}
		case p.isNormalIdent("forall"):
			f := p.parseTestBinderForall()
			body.Items = append(body.Items, TestBinderItem{Kind: TestBinderItemForall, Forall: f})
		case p.isNormalIdent("exists"):
			sp := p.token.Span
			p.bump()
			params := p.parseGenerics().Params
			b := p.parseTestBinderBody()
			body.Items = append(body.Items, TestBinderItem{Kind: TestBinderItemExists,
				Exists: &TestBinderExists{Span: sp, Params: params, Body: b}})
		case p.token.IsLifetime() && p.lookAhead(1).Kind == TokEq:
			lhs := p.expectLifetime()
			p.expect(TokEq)
			if !p.token.IsLifetime() {
				p.unexpected()
			}
			rhs := p.expectLifetime()
			body.Items = append(body.Items, TestBinderItem{Kind: TestBinderItemRegionEquality,
				RegionEquality: &TestBinderRegionEquality{Lhs: *lhs, Rhs: *rhs}})
		default:
			body.Items = append(body.Items, TestBinderItem{Kind: TestBinderItemConstraint, Constraint: p.parseTestBinderConstraint()})
		}
	})
	body.Span = sp.To(p.prevToken.Span)
	return body
}

// parseWherePredicatesList parses where predicates without the `where`.
func (p *Parser) parseWherePredicatesList() []*WherePredicate {
	var preds []*WherePredicate
	for {
		start := p.startCollect()
		attrs := p.parseOuterAttributes()
		lo := p.token.Span
		var kind WherePredicateKind
		if p.token.Kind == TokLifetime && !p.lookAhead(1).IsLikePlus() {
			lt := p.expectLifetime()
			p.expect(TokColon)
			kind = &WhereRegionPredicate{Lifetime: *lt, Bounds: p.parseLtParamBounds()}
		} else if p.checkType() {
			kind = p.parseTyWherePredicateKind()
		} else {
			return preds
		}
		sp := lo.To(p.prevToken.Span)
		preds = append(preds, &WherePredicate{Attrs: attrs, Kind: kind, Span: sp, Tokens: p.collectFrom(start, sp)})
		if !p.eat(TokComma) {
			return preds
		}
	}
}

func (p *Parser) parseTestBinderForall() *TestBinderForall {
	f := &TestBinderForall{Span: p.token.Span}
	p.bump()
	f.Generics = p.parseGenerics()
	f.Generics.WhereClause = p.parseWhereClause()
	f.Body = p.parseTestBinderBody()
	if p.isNormalIdent("expect") {
		p.bump()
		f.HasAssert = true
		f.AssertOnExit = []*TestBinderConstraint{}
		p.parseDelimCommaSeq(TokOpenBrace, TokCloseBrace, func() {
			f.AssertOnExit = append(f.AssertOnExit, p.parseTestBinderConstraint())
		})
	}
	return f
}

func (p *Parser) parseTestBinderConstraint() *TestBinderConstraint {
	list := func(k TestBinderConstraintKind) *TestBinderConstraint {
		p.bump()
		c := &TestBinderConstraint{Kind: k}
		p.parseDelimCommaSeq(TokOpenBrace, TokCloseBrace, func() { c.Items = append(c.Items, p.parseTestBinderConstraint()) })
		return c
	}
	switch {
	case p.isNormalIdent("and"):
		return list(TestBinderAnd)
	case p.isNormalIdent("or"):
		return list(TestBinderOr)
	case p.isNormalIdent("ambiguity"):
		sp := p.token.Span
		p.bump()
		return &TestBinderConstraint{Kind: TestBinderAmbiguity, Span: sp}
	case p.checkKeyword(KwFor):
		lo := p.token.Span
		pr := p.parseTyWherePredicateKind()
		var rhs *Lifetime
		for _, b := range pr.Bounds {
			lt, ok := b.(*Lifetime)
			if !ok || rhs != nil {
				p.fail(b.BoundSpan(), "only a single lifetime bound is supported here")
			}
			rhs = lt
		}
		if rhs == nil {
			p.fail(pr.BoundedTy.Span, "expected a single lifetime on the rhs of this constraint")
		}
		return &TestBinderConstraint{Kind: TestBinderAliasOutlives, Bound: &TestBinderBoundTypeConstraint{
			Span: lo.To(p.prevToken.Span), Params: pr.BoundGenericParams, Lhs: pr.BoundedTy, Rhs: *rhs}}
	case p.token.IsLifetime():
		lhs := p.expectLifetime()
		p.expect(TokColon)
		if !p.token.IsLifetime() {
			p.unexpected()
		}
		rhs := p.expectLifetime()
		return &TestBinderConstraint{Kind: TestBinderLifetime, LhsLt: *lhs, RhsLt: *rhs}
	case p.checkType():
		lhs := p.parseTyForWhereClause()
		p.expect(TokColon)
		if !p.token.IsLifetime() {
			p.unexpected()
		}
		rhs := p.expectLifetime()
		return &TestBinderConstraint{Kind: TestBinderPlaceholderOutlives, LhsTy: lhs, RhsLt: *rhs}
	}
	p.fail(p.token.Span, "unexpected token")
	return nil
}
