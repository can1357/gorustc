package syntax

import (
	"cmd/compile/internal/rust/base"
)

// This file ports rustc_parse::parser::{attr, path, ty, generics, function}
// and the visibility/qualifier helpers of mod.rs.

func shrinkLo(sp base.Span) base.Span { sp.Hi = sp.Lo; return sp }
func shrinkHi(sp base.Span) base.Span { sp.Lo = sp.Hi; return sp }

func (p *Parser) mkTy(sp base.Span, k TyKind) *Ty {
	t := p.arena().tys.new()
	t.Kind, t.Span = k, sp
	return t
}

// ---- attributes (attr.rs) ----

func (p *Parser) parseOuterAttributes() []*Attribute {
	if p.token.Kind != TokPound && p.token.Kind != TokDocComment {
		return nil
	}
	a := p.arena()
	mark := len(a.attrScratch)
	defer func() { a.attrScratch = a.attrScratch[:mark] }()
	for {
		switch {
		case p.token.Kind == TokPound:
			at := p.parseAttribute()
			if at.Style == AttrInner {
				p.fail(at.Span, "an inner attribute is not permitted in this context")
			}
			a.attrScratch = append(a.attrScratch, at)
		case p.token.Kind == TokDocComment:
			kind, style, data := p.token.DocComment()
			if style != AttrOuter {
				p.fail(p.token.Span, "expected outer doc comment")
			}
			p.bump()
			d := p.mkDocComment(kind, AttrOuter, data, p.prevToken.Span)
			a.attrScratch = append(a.attrScratch, d)
		default:
			return a.attrPtrs.copyOf(a.attrScratch[mark:])
		}
	}
}

// parseAttribute parses `#[...]` or `#![...]`.
func (p *Parser) parseAttribute() *Attribute {
	start := p.startCollect()
	lo := p.token.Span
	p.expect(TokPound)
	style := AttrOuter
	if p.eat(TokBang) {
		style = AttrInner
	}
	p.expect(TokOpenBracket)
	item := p.parseAttrItem()
	p.expect(TokCloseBracket)
	sp := lo.To(p.prevToken.Span)
	return p.mkAttrFromItem(item, p.collectFrom(start, sp), style, sp)
}

func (p *Parser) parseAttrItem() AttrItem {
	var item AttrItem
	if p.eatMV(MetaVarMeta, func() { item = p.parseAttrItem() }) {
		return item
	}
	lo := p.token.Span
	isUnsafe := p.eatKeyword(KwUnsafe)
	if isUnsafe {
		item.Unsafety = Safety{Kind: SafetyUnsafe, Span: p.prevToken.Span}
		p.expect(TokOpenParen)
	}
	item.Path = p.parsePath(PathStyleMod)
	item.Args = p.parseAttrArgs()
	if isUnsafe {
		p.expect(TokCloseParen)
	}
	item.Span = lo.To(p.prevToken.Span)
	return item
}

func (p *Parser) parseAttrArgs() AttrArgs {
	if d, ok := p.parseDelimArgsInner(); ok {
		return AttrArgs{Kind: AttrArgsDelimited, Delim: d}
	}
	if p.eat(TokEq) {
		eq := p.prevToken.Span
		return AttrArgs{Kind: AttrArgsEq, EqSpan: eq, Expr: p.parseExprForceCollect()}
	}
	return AttrArgs{}
}

func (p *Parser) parseDelimArgsInner() (DelimArgs, bool) {
	switch p.token.Kind {
	case TokOpenParen, TokOpenBracket, TokOpenBrace:
	default:
		return DelimArgs{}, false
	}
	tt := p.parseTokenTree()
	g := tt.Group
	return DelimArgs{DSpan: g.DSpan, Delim: g.Delim, Tokens: g.Stream}, true
}

func (p *Parser) parseDelimArgs() *DelimArgs {
	d, ok := p.parseDelimArgsInner()
	if !ok {
		p.fail(p.token.Span, "expected one of `(`, `[`, or `{`, found %s", p.tokenDescr())
	}
	return &d
}

func (p *Parser) parseInnerAttributes() []*Attribute {
	if p.token.Kind != TokPound && p.token.Kind != TokDocComment {
		return nil
	}
	a := p.arena()
	mark := len(a.attrScratch)
	defer func() { a.attrScratch = a.attrScratch[:mark] }()
	for {
		if p.token.Kind == TokPound && p.lookAhead(1).Kind == TokBang {
			at := p.parseAttribute()
			a.attrScratch = append(a.attrScratch, at)
			continue
		}
		if p.token.Kind == TokDocComment {
			kind, style, data := p.token.DocComment()
			if style == AttrInner {
				p.bump()
				d := p.mkDocComment(kind, style, data, p.prevToken.Span)
				a.attrScratch = append(a.attrScratch, d)
				continue
			}
		}
		return a.attrPtrs.copyOf(a.attrScratch[mark:])
	}
}

func (p *Parser) parseMetaItemLit() (MetaItemLit, bool) {
	t := p.token
	if t.Kind == TokOpenInvisible {
		var lit MetaItemLit
		ok := false
		if p.eatMetaVarSeq(func(m MetaVarKind) bool {
			return m.Tag == MetaVarLiteral || (m.Tag == MetaVarExpr && m.CanBeginLiteralMaybeMinus)
		}, func() { lit, ok = p.parseMetaItemLit() }) && ok {
			return lit, true
		}
		return MetaItemLit{}, false
	}
	lit, ok := MetaItemLitFromToken(t)
	if !ok {
		return MetaItemLit{}, false
	}
	p.bump()
	return lit, true
}

func (p *Parser) parseUnsuffixedMetaItemLit() MetaItemLit {
	lit, ok := p.parseMetaItemLit()
	if !ok {
		p.fail(p.token.Span, "expected unsuffixed literal, found %s", p.tokenDescr())
	}
	if lit.Suffix != "" {
		p.fail(lit.Span, "suffixed literals are not allowed in attributes")
	}
	return lit
}

func (p *Parser) parseMetaItem(allowUnsafe bool) *MetaItem {
	if m, ok := p.token.IsMetaVarSeq(); ok && m.Tag == MetaVarMeta {
		if !m.HasMetaForm {
			p.unexpected()
		}
		var ai AttrItem
		p.eatMV(MetaVarMeta, func() { ai = p.parseAttrItem() })
		mi, _ := ai.Meta(ai.Span)
		return mi
	}
	if p.metaExprMV {
		var mi *MetaItem
		if p.eatMV(MetaVarExpr, func() { mi = p.parseMetaItem(allowUnsafe) }) {
			return mi
		}
	}
	lo := p.token.Span
	var unsafety Safety
	isUnsafe := allowUnsafe && p.eatKeyword(KwUnsafe)
	if isUnsafe {
		unsafety = Safety{Kind: SafetyUnsafe, Span: p.prevToken.Span}
		p.expect(TokOpenParen)
	}
	path := p.parsePath(PathStyleMod)
	kind := p.parseMetaItemKind()
	if isUnsafe {
		p.expect(TokCloseParen)
	}
	return &MetaItem{Unsafety: unsafety, Path: path, Kind: kind, Span: lo.To(p.prevToken.Span)}
}

func (p *Parser) parseMetaItemKind() MetaItemKind {
	if p.eat(TokEq) {
		return MetaItemKind{Kind: MetaNameValue, Lit: p.parseUnsuffixedMetaItemLit()}
	}
	if p.check(TokOpenParen) {
		var list []MetaItemInner
		p.parseParenCommaSeq(func() { list = append(list, p.parseMetaItemInner()) })
		return MetaItemKind{Kind: MetaList, List: list}
	}
	return MetaItemKind{Kind: MetaWord}
}

func (p *Parser) parseMetaItemInner() MetaItemInner {
	if lit, ok := p.parseMetaItemLit(); ok {
		if lit.Suffix != "" {
			p.fail(lit.Span, "suffixed literals are not allowed in attributes")
		}
		return MetaItemInner{Lit: &lit}
	}
	return MetaItemInner{Item: p.parseMetaItem(false)}
}

// ---- paths (path.rs) ----

func (p *Parser) parseQPath(style PathStyle) (*QSelf, Path) {
	// The leading `<` is consumed here, unlike rustc where callers eat it.
	if !p.eatLt() {
		p.unexpected()
	}
	return p.parseQPathAfterLt(style)
}

func (p *Parser) parseQPathAfterLt(style PathStyle) (*QSelf, Path) {
	lo := p.prevToken.Span
	ty := p.parseTy()
	var path Path
	var pathSpan base.Span
	if p.eatKeyword(KwAs) {
		plo := p.token.Span
		path = p.parsePath(PathStyleType)
		pathSpan = plo.To(p.prevToken.Span)
	} else {
		pathSpan = p.token.Span
		path = Path{Span: pathSpan}
	}
	p.expectGt()
	coupler := p.isImportCoupler()
	if !coupler {
		p.expect(TokPathSep)
	}
	q := &QSelf{Ty: ty, PathSpan: pathSpan, Position: len(path.Segments)}
	if !coupler {
		path.Segments = p.parsePathSegments(path.Segments, style)
	}
	path.Span = lo.To(p.prevToken.Span)
	return q, path
}

func (p *Parser) isImportCoupler() bool {
	if p.token.Kind != TokPathSep {
		return false
	}
	k := p.lookAhead(1).Kind
	return k == TokOpenBrace || k == TokStar
}

func (p *Parser) parsePath(style PathStyle) Path {
	var path Path
	reject := func() {
		if style == PathStyleMod {
			for _, s := range path.Segments {
				if s.Args != nil {
					p.fail(s.Args.ArgsSpan(), "unexpected generic arguments in path")
				}
			}
		}
	}
	if p.eatMV(MetaVarPath, func() { path = p.parsePath(PathStyleType) }) {
		reject()
		return path
	}
	if p.eatMetaVarSeq(func(m MetaVarKind) bool { return m.Tag == MetaVarTy && m.IsPath },
		func() { path = p.parsePath(PathStyleType) }) {
		reject()
		return path
	}
	lo := p.token.Span
	var segs []PathSegment
	if p.eat(TokPathSep) {
		segs = append(segs, PathRootSegment(shrinkLo(lo)))
	}
	segs = p.parsePathSegments(segs, style)
	return Path{Segments: segs, Span: lo.To(p.prevToken.Span)}
}

// parsePathSegments parses `seg (:: seg)*` and returns segs followed by
// the parsed segments.
func (p *Parser) parsePathSegments(segs []PathSegment, style PathStyle) []PathSegment {
	a := p.arena()
	mark := len(a.segScratch)
	a.segScratch = append(a.segScratch, segs...)
	defer func() { a.segScratch = a.segScratch[:mark] }()
	for {
		seg := p.parsePathSegment(style)
		a.segScratch = append(a.segScratch, seg)
		if p.isImportCoupler() || !p.eat(TokPathSep) {
			return a.segs.copyOf(a.segScratch[mark:])
		}
	}
}

func isArgsStart(t Token) bool {
	switch t.Kind {
	case TokLt, TokShl, TokOpenParen, TokLArrow:
		return true
	}
	return false
}

func (p *Parser) parsePathSegment(style PathStyle) PathSegment {
	ident := p.parsePathSegmentIdent()
	if !(style == PathStyleType && isArgsStart(p.token) ||
		style != PathStyleMod && p.token.Kind == TokPathSep && isArgsStart(p.lookAhead(1))) {
		return PathSegment{Ident: ident}
	}
	p.eat(TokPathSep)
	lo := p.token.Span
	var args GenericArgs
	if p.eatLt() {
		a := p.parseAngleArgs()
		p.expectGt()
		args = &AngleBracketedArgs{Args: a, Span: lo.To(p.prevToken.Span)}
	} else if p.token.Kind == TokOpenParen && p.lookAhead(1).Kind == TokDotDot {
		p.bump()
		p.bump()
		p.expect(TokCloseParen)
		args = &ParenthesizedElidedArgs{Span: lo.To(p.prevToken.Span)}
	} else {
		var inputs []*Param
		first := true
		mode := fnParseMode{reqName: reqNameNever, ctx: fnCtxParenArgs}
		p.parseParenCommaSeq(func() {
			inputs = append(inputs, p.parseParamGeneral(&mode, first))
			first = false
		})
		inputsSpan := lo.To(p.prevToken.Span)
		out := p.parseRetTy(false)
		args = &ParenthesizedArgs{Span: ident.Span.To(p.prevToken.Span), Inputs: inputs,
			InputsSpan: inputsSpan, Output: out}
	}
	return PathSegment{Ident: ident, Args: args}
}

func (p *Parser) parsePathSegmentIdent() base.Ident {
	if id, ok := p.token.NonRawIdent(); ok && IsPathSegmentKeyword(id.Name) {
		p.bump()
		return id
	}
	return p.parseIdent()
}

func (p *Parser) parseAngleArgs() []AngleBracketedArg {
	var args []AngleBracketedArg
	for {
		a := p.parseAngleArg()
		if a == nil {
			break
		}
		args = append(args, a)
		if !p.eat(TokComma) {
			break
		}
	}
	return args
}

func (p *Parser) parseAngleArg() AngleBracketedArg {
	lo := p.token.Span
	arg := p.parseGenericArg()
	if arg == nil {
		return nil
	}
	if p.token.Kind != TokColon && p.token.Kind != TokEq {
		return arg
	}
	ty, ok := arg.(*Ty)
	if !ok {
		return arg
	}
	var ident base.Ident
	var genArgs GenericArgs
	switch k := ty.Kind.(type) {
	case *TyPath:
		if k.QSelf != nil || len(k.Path.Segments) != 1 {
			return arg
		}
		ident, genArgs = k.Path.Segments[0].Ident, k.Path.Segments[0].Args
	case *TyTraitObject:
		if k.Syntax == TraitObjectNone && len(k.Bounds) == 1 {
			if pt, ok := k.Bounds[0].(*PolyTraitRef); ok && pt.Modifiers == (TraitBoundModifiers{}) &&
				len(pt.TraitRef.Path.Segments) == 1 {
				p.fail(ty.Span, "`for<...>` is not allowed on associated type bounds")
			}
		}
		return arg
	default:
		return arg
	}
	var kind AssocItemConstraintKind
	if p.eat(TokColon) {
		kind = &AssocConstraintBound{Bounds: p.parseGenericBounds()}
	} else {
		p.expect(TokEq)
		switch t := p.parseGenericArg().(type) {
		case *Ty:
			kind = &AssocConstraintEquality{Term: t}
		case *AnonConst:
			kind = &AssocConstraintEquality{Term: t}
		default:
			p.fail(p.token.Span, "missing type to the right of `=`")
		}
	}
	return &AssocItemConstraint{Ident: ident, GenArgs: genArgs, Kind: kind, Span: lo.To(p.prevToken.Span)}
}

func (p *Parser) exprIsValidConstArg(e *Expr) bool {
	switch k := e.Kind.(type) {
	case *ExprBlock, *ExprLit, *ExprIncludedBytes, *ExprConstBlock:
		return true
	case *ExprUnary:
		_, ok := k.Expr.Kind.(*ExprLit)
		return k.Op == UnNeg && ok
	case *ExprPath:
		return k.QSelf == nil && len(k.Path.Segments) == 1 && k.Path.Segments[0].Args == nil
	}
	return false
}

func (p *Parser) parseConstArg() *AnonConst {
	var v *Expr
	if p.token.Kind == TokOpenBrace {
		v = p.parseExprBlock(nil, p.token.Span, BlockDefault)
	} else {
		v = p.parseExprRes(resConstExpr)
		if !p.exprIsValidConstArg(v) {
			p.fail(v.Span, "expressions must be enclosed in braces to be used as const generic arguments")
		}
	}
	return &AnonConst{Value: v}
}

func (p *Parser) parseGenericArg() GenericArg {
	if p.token.Kind == TokLifetime && !p.lookAhead(1).IsLikePlus() {
		return p.expectLifetime()
	}
	if p.checkConstArg() {
		return p.parseConstArg()
	}
	if p.checkType() {
		return p.parseTy()
	}
	return nil
}

// ---- types (ty.rs) ----

func (p *Parser) parseTy() *Ty { return p.parseTyCommon(true, false, rrsYes) }

func (p *Parser) parseTyForParam() *Ty { return p.parseTyCommon(true, true, rrsYes) }

func (p *Parser) parseTyNoPlus() *Ty { return p.parseTyCommon(false, false, rrsYes) }

func (p *Parser) parseTyForWhereClause() *Ty { return p.parseTyCommon(true, false, rrsOnlyFatArrow) }

// recoverReturnSign only matters to rustc's recovery; it is kept for
// parity of call sites.
type recoverReturnSign uint8

const (
	rrsYes recoverReturnSign = iota
	rrsOnlyFatArrow
	rrsNo
)

func (p *Parser) parseRetTy(allowPlus bool) FnRetTy {
	if p.eat(TokRArrow) {
		return FnRetTy{Ty: p.parseTyCommon(allowPlus, false, rrsYes)}
	}
	return FnRetTy{Span: shrinkHi(p.prevToken.Span)}
}

func (p *Parser) parseTyCommon(allowPlus, allowCVariadic bool, rrs recoverReturnSign) *Ty {
	var ty *Ty
	if p.eatMV(MetaVarTy, func() { ty = p.parseTy() }) {
		return ty
	}
	lo := p.token.Span
	var kind TyKind
	switch {
	case p.check(TokOpenParen):
		kind = p.parseParenStartTy(lo, allowPlus)
	case p.eat(TokBang):
		kind = &TyNever{}
	case p.eat(TokStar):
		var m Mutability
		if p.eatKeyword(KwMut) {
			m = MutMut
		} else if !p.eatKeyword(KwConst) {
			p.fail(p.prevToken.Span, "expected `mut` or `const` keyword in raw pointer type")
		}
		kind = &TyPtr{Mut: m, Elem: p.parseTyNoPlus()}
	case p.eat(TokOpenBracket):
		elem := p.parseTy()
		if p.eat(TokSemi) {
			n := p.parseExprAnonConst()
			p.expect(TokCloseBracket)
			kind = &TyArray{Elem: elem, Len: n}
		} else {
			p.expect(TokCloseBracket)
			kind = &TySlice{Elem: elem}
		}
	case p.check(TokAnd) || p.check(TokAndAnd):
		p.expectAnd()
		kind = p.parseBorrowedPointee()
	case p.token.IsKeyword(KwTypeof):
		p.fail(lo, "`typeof` is a reserved keyword but unimplemented")
	case p.eatKeyword(KwUnderscore):
		kind = &TyInfer{}
	case p.checkFnFrontMatter(false):
		kind = p.parseTyFnPtr(lo, nil)
	case p.checkKeyword(KwFor):
		params := p.parseHigherRankedBinder()
		if p.checkFnFrontMatter(false) {
			kind = p.parseTyFnPtr(lo, params)
		} else {
			path := p.parsePath(PathStyleType)
			kind = p.finishBareTraitObjectTy(params, path, lo, allowPlus && p.checkPlus(), false)
		}
	case p.eatKeyword(KwImpl):
		kind = &TyImplTrait{Bounds: p.parseGenericBounds()}
	case p.canBeginDynTy():
		p.bump()
		kind = &TyTraitObject{Bounds: p.parseGenericBounds(), Syntax: TraitObjectDyn}
	case p.eatLt():
		q, path := p.parseQPathAfterLt(PathStyleType)
		kind = p.mkTyPath(q, path)
	case (p.token.IsKeyword(KwConst) || p.token.IsKeyword(KwMut)) && p.lookAhead(1).Kind == TokStar:
		p.fail(lo, "raw pointer types must be written as `*const T` or `*mut T`")
	case p.checkPath():
		kind = p.parsePathStartTy(lo, allowPlus)
	case p.canBeginBound():
		kind = p.parseBareTraitObjectTy(lo, allowPlus)
	case p.check(TokDotDotDot):
		if !allowCVariadic {
			p.fail(lo, "`...` is not allowed in this position")
		}
		p.bump()
		kind = &TyCVarArgs{}
	case p.checkKeyword(KwUnsafe) && p.lookAhead(1).Kind == TokLt:
		p.bump()
		p.expectLt()
		params := p.parseGenericParams()
		p.expectGt()
		kind = &UnsafeBinderTy{GenericParams: params, InnerTy: p.parseTy()}
	case p.eatForcedKeyword(KwFieldOf):
		kind = p.parseTyFieldOf()
	default:
		p.fail(lo, "expected type, found %s", p.tokenDescr())
	}
	return p.mkTy(lo.To(p.prevToken.Span), kind)
}

func (p *Parser) parseTyFieldOf() TyKind {
	p.expect(TokOpenParen)
	container := p.parseTy()
	p.expect(TokComma)
	fields := p.parseFloatingFieldAccess()
	p.eat(TokComma)
	sp := p.token.Span
	p.expect(TokCloseParen)
	switch len(fields) {
	case 1:
		return &TyFieldOf{Ty: container, Field: fields[0]}
	case 2:
		return &TyFieldOf{Ty: container, Variant: fields[0], Field: fields[1]}
	}
	p.fail(sp, "`field_of` expects dot-separated field and variant names")
	return nil
}

func (p *Parser) parseParenStartTy(lo base.Span, allowPlus bool) TyKind {
	var ts []*Ty
	insideTrailingPlus := false
	trailing := p.parseParenCommaSeq(func() {
		ts = append(ts, p.parseTy())
		insideTrailingPlus = p.prevToken.Kind == TokPlus
	})
	if len(ts) != 1 || trailing {
		return &TyTup{Elems: ts}
	}
	ty := ts[0]
	eligible := allowPlus && p.token.IsLikePlus()
	switch k := ty.Kind.(type) {
	case *TyPath:
		if eligible && k.QSelf == nil {
			return p.finishBareTraitObjectTy(nil, k.Path, lo, true, true)
		}
	case *TyTraitObject:
		if eligible && k.Syntax == TraitObjectNone && !insideTrailingPlus && len(k.Bounds) == 1 {
			switch k.Bounds[0].(type) {
			case *PolyTraitRef, *Lifetime:
				p.eatPlus()
				bounds := append(k.Bounds, p.parseGenericBounds()...)
				return &TyTraitObject{Bounds: bounds, Syntax: TraitObjectNone}
			}
		}
	}
	return &TyParen{Ty: ty}
}

func (p *Parser) parseBareTraitObjectTy(lo base.Span, allowPlus bool) TyKind {
	if p.token.Kind == TokLifetime && !p.lookAhead(1).IsLikePlus() {
		p.fail(lo, "lifetime in trait object type must be followed by `+`")
	}
	return &TyTraitObject{Bounds: p.parseGenericBoundsCommon(allowPlus), Syntax: TraitObjectNone}
}

func (p *Parser) finishBareTraitObjectTy(params []*GenericParam, path Path, lo base.Span, parsePlus, parens bool) TyKind {
	bounds := []GenericBound{&PolyTraitRef{BoundGenericParams: params, TraitRef: TraitRef{Path: path},
		Span: lo.To(p.prevToken.Span), Parens: parens}}
	if parsePlus {
		p.eatPlus()
		bounds = append(bounds, p.parseGenericBounds()...)
	}
	return &TyTraitObject{Bounds: bounds, Syntax: TraitObjectNone}
}

func (p *Parser) parseBorrowedPointee() TyKind {
	var lt *Lifetime
	if p.token.Kind == TokLifetime {
		lt = p.expectLifetime()
	}
	pinned, m := p.parsePinAndMut()
	ty := p.parseTyNoPlus()
	if pinned == Pinned {
		return &TyPinnedRef{Lifetime: lt, Elem: ty, Mut: m}
	}
	return &TyRef{Lifetime: lt, Elem: ty, Mut: m}
}

func (p *Parser) parsePinAndMut() (Pinnedness, Mutability) {
	if p.token.IsKeyword(KwPin) && p.lookAhead(1).IsMutability() {
		p.bump()
		if p.eatKeyword(KwMut) {
			return Pinned, MutMut
		}
		p.expectKeyword(KwConst)
		return Pinned, MutNot
	}
	return PinNot, p.parseMutability()
}

func (p *Parser) parseMutability() Mutability {
	if p.eatKeyword(KwMut) {
		return MutMut
	}
	return MutNot
}

func (p *Parser) parseTyFnPtr(lo base.Span, params []*GenericParam) TyKind {
	spanStart := p.token.Span
	h := p.parseFnFrontMatter(true)
	mode := fnParseMode{reqName: reqNameNever, ctx: fnCtxFnPtr}
	decl := p.parseFnDecl(&mode, false)
	return &FnPtrTy{Ext: h.Ext, Safety: h.Safety, GenericParams: params, Decl: decl,
		DeclSpan: spanStart.To(p.prevToken.Span)}
}

func (p *Parser) parseUseBound(lo base.Span, parens bool) GenericBound {
	p.expectLt()
	var args []PreciseCapturingArg
	first := true
	for p.token.Kind != TokGt && p.token.Kind != TokGe && p.token.Kind != TokShr && !p.token.IsCloseDelimOrEOF() {
		if !first {
			p.expect(TokComma)
			if p.token.Kind == TokGt || p.token.Kind == TokGe || p.token.Kind == TokShr {
				break
			}
		}
		first = false
		switch {
		case p.checkKeyword(KwSelfUpper):
			p.bump()
			id, _, _ := p.prevToken.Ident()
			args = append(args, &PreciseCapturingPath{Path: PathFromIdent(id)})
		case p.checkIdent():
			args = append(args, &PreciseCapturingPath{Path: PathFromIdent(p.parseIdent())})
		case p.token.Kind == TokLifetime:
			args = append(args, p.expectLifetime())
		default:
			p.unexpected()
		}
	}
	p.expectGt()
	if parens {
		p.fail(lo, "precise capturing lists may not be parenthesized")
	}
	return &PreciseCapturing{Args: args, Span: lo.To(p.prevToken.Span)}
}

// canBeginDynBoundInRust2015 decides whether a 2015 `dyn` identifier starts
// a trait object.
func (p *Parser) canBeginDynBoundInRust2015(t Token) bool {
	if t.IsPathStart(p.tokEd(t)) {
		return t.Kind != TokPathSep && t.Kind != TokLt && t.Kind != TokShl
	}
	return t.Kind == TokOpenParen || t.Kind == TokQuestion || t.IsLifetime() || t.IsKeyword(KwFor)
}

func (p *Parser) canBeginDynTy() bool {
	return p.token.IsKeyword(KwDyn) && (p.edition(p.tokenUninterpolatedSpan()) >= base.Edition2018 ||
		p.canBeginDynBoundInRust2015(p.lookAhead(1)))
}

func (p *Parser) parsePathStartTy(lo base.Span, allowPlus bool) TyKind {
	path := p.parsePath(PathStyleType)
	if p.eat(TokBang) {
		return &MacCall{Path: path, Args: p.parseDelimArgs()}
	}
	if allowPlus && p.checkPlus() {
		return p.finishBareTraitObjectTy(nil, path, lo, true, false)
	}
	return p.mkTyPath(nil, path)
}

func (p *Parser) parseGenericBounds() []GenericBound { return p.parseGenericBoundsCommon(true) }

func (p *Parser) parseGenericBoundsCommon(allowPlus bool) []GenericBound {
	var bounds []GenericBound
	for p.canBeginBound() {
		bounds = append(bounds, p.parseGenericBound())
		if !allowPlus || !p.eatPlus() {
			break
		}
	}
	return bounds
}

func (p *Parser) canBeginBound() bool {
	return p.checkPath() || p.token.Kind == TokLifetime || p.check(TokBang) || p.check(TokQuestion) ||
		p.check(TokTilde) || p.checkKeyword(KwFor) || p.check(TokOpenParen) ||
		p.canBeginMaybeConstBound() || p.checkKeyword(KwConst) || p.checkKeyword(KwAsync) ||
		p.checkKeyword(KwUse)
}

func (p *Parser) canBeginMaybeConstBound() bool {
	return p.check(TokOpenBracket) && p.lookAhead(1).IsKeyword(KwConst) &&
		p.lookAhead(2).Kind == TokCloseBracket
}

func (p *Parser) parseGenericBound() GenericBound {
	leading := p.prevToken
	lo := p.token.Span
	parens := p.eat(TokOpenParen)
	if p.token.Kind == TokLifetime {
		return p.parseLifetimeBound(lo, parens)
	}
	if p.eatKeyword(KwUse) {
		return p.parseUseBound(lo, parens)
	}
	return p.parseTraitBound(lo, parens, leading)
}

func (p *Parser) parseLifetimeBound(lo base.Span, parens bool) GenericBound {
	lt := p.expectLifetime()
	if parens {
		p.fail(lo, "lifetime bounds may not be parenthesized")
	}
	return lt
}

func (p *Parser) parseTraitBoundModifiers() TraitBoundModifiers {
	var m TraitBoundModifiers
	m.Constness = p.parseBoundConstness()
	if p.edition(p.tokenUninterpolatedSpan()) >= base.Edition2018 && p.eatKeyword(KwAsync) {
		m.Asyncness = BoundAsyncness{Async: true, Span: p.prevToken.Span}
	}
	if p.eat(TokQuestion) {
		m.Polarity = BoundPolarity{Kind: BoundMaybe, Span: p.prevToken.Span}
	} else if p.eat(TokBang) {
		m.Polarity = BoundPolarity{Kind: BoundNegative, Span: p.prevToken.Span}
	}
	if m.Polarity.Kind != BoundPositive && (m.Asyncness.Async || m.Constness.Kind != BoundConstNever) {
		p.fail(m.Polarity.Span, "polarity modifiers cannot be combined with `const`/`async`")
	}
	return m
}

func (p *Parser) parseBoundConstness() BoundConstness {
	switch {
	case p.eat(TokTilde):
		lo := p.prevToken.Span
		p.expectKeyword(KwConst)
		return BoundConstness{Kind: BoundConstMaybe, Span: lo.To(p.prevToken.Span)}
	case p.canBeginMaybeConstBound():
		lo := p.token.Span
		p.bump()
		p.bump()
		p.bump()
		return BoundConstness{Kind: BoundConstMaybe, Span: lo.To(p.prevToken.Span)}
	case p.eatKeyword(KwConst):
		return BoundConstness{Kind: BoundConstAlways, Span: p.prevToken.Span}
	}
	return BoundConstness{}
}

func (p *Parser) parseTraitBound(lo base.Span, parens bool, leading Token) GenericBound {
	params := p.parseHigherRankedBinder()
	mods := p.parseTraitBoundModifiers()
	if p.token.Kind == TokLifetime {
		p.fail(p.token.Span, "lifetime bounds cannot have modifiers")
	}
	if p.token.IsKeyword(KwFor) {
		p.fail(p.token.Span, "`for<...>` binder not allowed after modifiers")
	}
	if !p.token.IsPathStart(p.ed()) && p.token.CanBeginType(p.ed()) {
		p.fail(p.token.Span, "expected a trait, found type")
	}
	path := p.parsePath(PathStyleType)
	if parens {
		p.expect(TokCloseParen)
	}
	return &PolyTraitRef{BoundGenericParams: params, Modifiers: mods, TraitRef: TraitRef{Path: path},
		Span: lo.To(p.prevToken.Span), Parens: parens}
}

func (p *Parser) parseHigherRankedBinder() []*GenericParam {
	if !p.eatKeyword(KwFor) {
		return nil
	}
	p.expectLt()
	params := p.parseGenericParams()
	p.expectGt()
	if params == nil {
		params = []*GenericParam{}
	}
	return params
}

func (p *Parser) expectLifetime() *Lifetime {
	id, kind, ok := p.token.Lifetime()
	if !ok {
		base.Bugf("expectLifetime: not a lifetime")
	}
	if kind == IdentNormal && IsReservedLifetimeName(id.Name[1:], p.ed()) {
		p.fail(id.Span, "lifetimes cannot use keyword names")
	}
	p.bump()
	return &Lifetime{Ident: id}
}

// ---- generics (generics.rs) ----

func (p *Parser) parseLtParamBounds() []GenericBound {
	var bounds []GenericBound
	for p.token.Kind == TokLifetime {
		bounds = append(bounds, p.expectLifetime())
		if !p.eatPlus() {
			break
		}
	}
	return bounds
}

func (p *Parser) parseTyParam(attrs []*Attribute) *GenericParam {
	ident := p.parseIdent()
	gp := &GenericParam{Ident: ident, Attrs: attrs}
	if p.eat(TokColon) {
		gp.ColonSpan = SomeSpan(p.prevToken.Span)
		gp.Bounds = p.parseGenericBounds()
	}
	var def *Ty
	if p.eat(TokEq) {
		def = p.parseTy()
	}
	gp.Kind = &GenericParamType{Default: def}
	return gp
}

func (p *Parser) parseConstParam(attrs []*Attribute) *GenericParam {
	constSpan := p.token.Span
	p.expectKeyword(KwConst)
	ident := p.parseIdent()
	p.expect(TokColon)
	ty := p.parseTy()
	var def *AnonConst
	sp := constSpan.To(ty.Span)
	if p.eat(TokEq) {
		def = p.parseConstArg()
		sp = constSpan.To(def.Value.Span)
	}
	return &GenericParam{Ident: ident, Attrs: attrs, Kind: &GenericParamConst{Ty: ty, Span: sp, Default: def}}
}

func (p *Parser) parseGenericParams() []*GenericParam {
	var params []*GenericParam
	for {
		start := p.startCollect()
		attrs := p.parseOuterAttributes()
		var param *GenericParam
		switch {
		case p.token.Kind == TokLifetime:
			lt := p.expectLifetime()
			param = &GenericParam{Ident: lt.Ident, Attrs: attrs, Kind: &GenericParamLifetime{}}
			if p.eat(TokColon) {
				param.ColonSpan = SomeSpan(p.prevToken.Span)
				param.Bounds = p.parseLtParamBounds()
			}
		case p.checkKeyword(KwConst):
			param = p.parseConstParam(attrs)
		case p.checkIdent():
			param = p.parseTyParam(attrs)
		default:
			if len(attrs) > 0 {
				p.fail(attrs[0].Span, "attribute without generic parameters")
			}
			return params
		}
		done := !p.eat(TokComma)
		param.Tokens = p.collectFrom(start, param.Ident.Span)
		params = append(params, param)
		if done {
			return params
		}
	}
}

func (p *Parser) parseGenerics() Generics {
	lo := p.token.Span
	var g Generics
	if p.eatLt() {
		g.Params = p.parseGenericParams()
		p.expectGt()
		g.Span = lo.To(p.prevToken.Span)
	} else {
		g.Span = shrinkHi(p.prevToken.Span)
	}
	g.WhereClause.Span = shrinkHi(p.prevToken.Span)
	return g
}

func (p *Parser) parseContract() *FnContract {
	var c FnContract
	if p.token.IsKeyword(KwContractRequires) {
		p.bump()
		b := p.parseBlock()
		var pre *Expr
		if n := len(b.Stmts); n > 0 {
			if e, ok := b.Stmts[n-1].Kind.(*StmtExpr); ok {
				pre = e.Expr
			}
			c.Declarations = b.Stmts[:n-1]
		}
		if pre == nil {
			pre = &Expr{Kind: &ExprTup{}, Span: b.Span}
		}
		c.Requires = p.mkClosureExpr(pre.Span, pre)
	}
	if p.token.IsKeyword(KwContractEnsures) {
		p.bump()
		c.Ensures = p.parseExpr()
	}
	if c.Requires == nil && c.Ensures == nil {
		return nil
	}
	return &c
}

// mkClosureExpr wraps body in a parameterless closure (rustc's
// mk_closure_expr).
func (p *Parser) mkClosureExpr(sp base.Span, body *Expr) *Expr {
	return &Expr{Span: sp, Kind: &Closure{
		CaptureClause: CaptureBy{Kind: CaptureByRef},
		FnDecl:        &FnDecl{Output: FnRetTy{Span: sp}},
		Body:          body, FnDeclSpan: sp, FnArgSpan: sp,
	}}
}

func (p *Parser) parseWhereClause() WhereClause {
	if !p.eatKeyword(KwWhere) {
		return WhereClause{Span: shrinkHi(p.prevToken.Span)}
	}
	whereLo := p.prevToken.Span
	if p.chooseGenericsOverQPath(0) {
		g := p.parseGenerics()
		p.fail(g.Span, "generic parameters on `where` clauses are reserved for future use")
	}
	var preds []*WherePredicate
	for {
		start := p.startCollect()
		attrs := p.parseOuterAttributes()
		predLo := p.token.Span
		var kind WherePredicateKind
		if p.token.Kind == TokLifetime && !p.lookAhead(1).IsLikePlus() {
			lt := p.expectLifetime()
			p.expect(TokColon)
			kind = &WhereRegionPredicate{Lifetime: *lt, Bounds: p.parseLtParamBounds()}
		} else if p.checkType() {
			kind = p.parseTyWherePredicateKind()
		} else {
			if len(attrs) > 0 {
				p.fail(attrs[len(attrs)-1].Span, "attribute without where predicates")
			}
			break
		}
		sp := predLo.To(p.prevToken.Span)
		preds = append(preds, &WherePredicate{Attrs: attrs, Kind: kind, Span: sp, Tokens: p.collectFrom(start, sp)})
		if !p.eat(TokComma) {
			break
		}
	}
	return WhereClause{HasWhereToken: true, Predicates: preds, Span: whereLo.To(p.prevToken.Span)}
}

func (p *Parser) parseTyWherePredicateKind() *WhereBoundPredicate {
	params := p.parseHigherRankedBinder()
	ty := p.parseTyForWhereClause()
	if p.eat(TokColon) {
		return &WhereBoundPredicate{BoundGenericParams: params, BoundedTy: ty, Bounds: p.parseGenericBounds()}
	}
	if p.token.Kind == TokEq || p.token.Kind == TokEqEq {
		p.fail(ty.Span, "equality constraints are not yet supported in `where` clauses")
	}
	p.unexpected()
	return nil
}

func (p *Parser) chooseGenericsOverQPath(start int) bool {
	if p.lookAhead(start).Kind != TokLt {
		return false
	}
	t1 := p.lookAhead(start + 1)
	if t1.Kind == TokPound || t1.Kind == TokGt {
		return true
	}
	if t1.IsLifetime() || t1.IsIdent() {
		switch p.lookAhead(start + 2).Kind {
		case TokGt, TokComma, TokColon, TokEq, TokQuestion:
			return true
		}
	}
	return t1.IsKeyword(KwConst)
}

// ---- functions (function.rs) ----

type fnContext uint8

const (
	fnCtxFree fnContext = iota
	fnCtxFnPtr
	fnCtxParenArgs
	fnCtxTrait
	fnCtxImpl
)

type reqNameFn func(ed base.Edition, dotDotDot bool) bool

func reqNameAlways(base.Edition, bool) bool { return true }
func reqNameNever(base.Edition, bool) bool  { return false }
func reqNameTrait(ed base.Edition, _ bool) bool {
	return ed >= base.Edition2018
}
func reqNameForeign(_ base.Edition, dotDotDot bool) bool { return !dotDotDot }

type fnParseMode struct {
	reqName          reqNameFn
	ctx              fnContext
	reqBody          bool
	allowConstParams bool
}

// checkFnFrontMatter reports whether a function header starts here.
func (p *Parser) checkFnFrontMatter(checkPub bool) bool {
	isQual := func(t Token, withPub bool) bool {
		if t.Kind != TokIdent || t.IdentKind() == IdentRaw {
			return false
		}
		switch t.str() {
		case KwGen, KwConst, KwAsync, KwUnsafe, KwSafe, KwExtern:
			return true
		case KwPub:
			return withPub
		}
		return false
	}
	if p.token.IsKeyword(KwFn) {
		return true
	}
	if isQual(p.token, checkPub) {
		t := p.lookAhead(1)
		if t.IsKeyword(KwFn) {
			return true
		}
		if isQual(t, checkPub) && t.IsReservedIdent(p.tokEd(t)) && !p.isUnsafeForeignMod() &&
			!p.isAsyncGenBlock() && !p.isKeywordAhead(2, KwAuto, KwTrait, KwImpl) {
			return true
		}
	}
	if p.token.IsKeyword(KwExtern) && p.lookAhead(1).CanBeginStringLiteral() {
		if tt := p.cursor.LookAhead(2); tt != nil && tt.Group == nil && tt.Token.IsKeyword(KwFn) {
			return true
		}
	}
	return false
}

func (p *Parser) parseFnFrontMatter(fnPtr bool) FnHeader {
	var h FnHeader
	h.Constness = p.parseConstness()
	if fnPtr && h.Constness.Yes {
		p.fail(h.Constness.Span, "an `fn` pointer type cannot be `const`")
	}
	h.CoroutineMarker = p.parseCoroutineMarker()
	if fnPtr && h.CoroutineMarker != nil && h.CoroutineMarker.Kind == CoroutineAsync {
		p.fail(h.CoroutineMarker.Span, "an `fn` pointer type cannot be `async`")
	}
	h.Safety = p.parseSafety()
	h.Ext = p.parseExtern()
	if m := h.CoroutineMarker; m != nil && m.Kind == CoroutineAsync && p.edition(m.Span) == base.Edition2015 {
		p.fail(m.Span, "`async fn` is not permitted in Rust 2015")
	}
	if !p.eatKeyword(KwFn) {
		p.fail(p.token.Span, "expected `fn`, found %s", p.tokenDescr())
	}
	return h
}

func (p *Parser) parseCoroutineMarker() *CoroutineMarker {
	sp := p.tokenUninterpolatedSpan()
	if p.eatKeyword(KwAsync) {
		if p.edition(p.tokenUninterpolatedSpan()) >= base.Edition2024 && p.eatKeyword(KwGen) {
			return &CoroutineMarker{Kind: CoroutineAsyncGen, Span: sp.To(p.prevTokenUninterpolatedSpan())}
		}
		return &CoroutineMarker{Kind: CoroutineAsync, Span: sp}
	}
	if p.edition(p.tokenUninterpolatedSpan()) >= base.Edition2024 && p.eatKeyword(KwGen) {
		return &CoroutineMarker{Kind: CoroutineGen, Span: sp}
	}
	return nil
}

func (p *Parser) parseSafety() Safety {
	if p.eatKeyword(KwUnsafe) {
		return Safety{Kind: SafetyUnsafe, Span: p.prevTokenUninterpolatedSpan()}
	}
	if p.eatKeyword(KwSafe) {
		return Safety{Kind: SafetySafe, Span: p.prevTokenUninterpolatedSpan()}
	}
	return Safety{}
}

func (p *Parser) parseConstness() Const { return p.parseConstnessInner(false) }

func (p *Parser) parseConstnessInner(isClosure bool) Const {
	if p.checkConstClosure() == isClosure {
		t := p.lookAhead(1)
		if t.Kind != TokOpenBrace && !t.IsMetaVarBlock() && p.eatKeyword(KwConst) {
			return Const{Yes: true, Span: p.prevTokenUninterpolatedSpan()}
		}
	}
	return Const{}
}

func (p *Parser) parseExtern() Extern {
	if !p.eatKeyword(KwExtern) {
		return Extern{}
	}
	sp := p.prevToken.Span
	if abi, ok := p.parseStrLit(); ok {
		return Extern{Kind: ExternExplicit, Abi: abi, Span: sp.To(abi.Span)}
	}
	return Extern{Kind: ExternImplicit, Span: sp}
}

func (p *Parser) parseFnDecl(mode *fnParseMode, retAllowPlus bool) *FnDecl {
	return &FnDecl{Inputs: p.parseFnParams(mode), Output: p.parseRetTy(retAllowPlus)}
}

func (p *Parser) parseFnParams(mode *fnParseMode) []*Param {
	if p.token.Kind != TokOpenParen {
		p.fail(shrinkHi(p.prevToken.Span), "missing parameters for function definition")
	}
	var params []*Param
	first := true
	p.parseParenCommaSeq(func() {
		params = append(params, p.parseParamGeneral(mode, first))
		first = false
	})
	return params
}

func (p *Parser) parseParamGeneral(mode *fnParseMode, first bool) *Param {
	lo := p.token.Span
	start := p.startCollect()
	attrs := p.parseOuterAttributes()
	if param := p.parseSelfParam(); param != nil {
		if !first {
			p.fail(param.Pat.Span, "unexpected `self` parameter in function")
		}
		param.Attrs = attrs
		param.Tokens = p.collectFrom(start, param.Span)
		return param
	}
	dotDotDot := p.token.Kind == TokDotDotDot
	reqName := mode.reqName(p.ed(), dotDotDot)
	if reqName && dotDotDot {
		reqName = false
	}
	isConst := false
	if mode.allowConstParams && p.token.IsKeyword(KwConst) {
		t1 := p.lookAhead(1)
		if t1.IsNonReservedIdent(p.tokEd(t1)) && p.lookAhead(2).Kind == TokColon {
			p.bump()
			isConst = true
		}
	}
	var pat *Pat
	var ty *Ty
	if reqName || p.isNamedParam() {
		var colon bool
		pat, colon = p.parseFnParamPatColon()
		if !colon {
			p.fail(p.token.Span, "expected one of `:`, `@`, or `|`, found %s", p.tokenDescr())
		}
		if isConst {
			ty = p.parseTy()
		} else {
			ty = p.parseTyForParam()
		}
	} else {
		ty = p.parseTyForParam()
		if p.token.Kind != TokComma && p.token.Kind != TokCloseParen {
			p.fail(p.token.Span, "expected one of `,` or `)`, found %s", p.tokenDescr())
		}
		pat = &Pat{Kind: &PatMissing{}, Span: ty.Span}
	}
	sp := lo.To(p.prevToken.Span)
	return &Param{Attrs: attrs, Pat: pat, Ty: ty, Span: sp, HasConstKeyword: isConst,
		Tokens: p.collectFrom(start, sp)}
}

func (p *Parser) parseSelfParam() *Param {
	isLifetime := func(n int) bool { return p.lookAhead(n).IsLifetime() }
	isIsolatedSelf := func(n int) bool {
		return p.isKeywordAhead(n, KwSelfLower) && p.lookAhead(n+1).Kind != TokPathSep
	}
	isIsolatedMutSelf := func(n int) bool { return p.isKeywordAhead(n, KwMut) && isIsolatedSelf(n+1) }
	isIsolatedPinConstSelf := func(n int) bool {
		return p.isKeywordAhead(n, KwPin) && p.isKeywordAhead(n+1, KwConst) && isIsolatedSelf(n+2)
	}
	isIsolatedPinMutSelf := func(n int) bool { return p.isKeywordAhead(n, KwPin) && isIsolatedMutSelf(n+1) }
	expectSelfIdent := func() base.Ident {
		id, _ := p.token.NonRawIdent()
		p.bump()
		return id
	}
	lo := p.token.Span
	var eself ExplicitSelf
	var ident base.Ident
	var hi base.Span
	switch {
	case p.token.Kind == TokAnd:
		hasLt := isLifetime(1)
		skip := 0
		if hasLt {
			skip = 1
		}
		var lt *Lifetime
		bumpAndLt := func() {
			p.bump()
			if hasLt {
				lt = p.expectLifetime()
			}
		}
		switch {
		case isIsolatedSelf(skip + 1):
			bumpAndLt()
			eself = ExplicitSelf{Kind: SelfRegion, Lifetime: lt, Mut: MutNot}
		case isIsolatedMutSelf(skip + 1):
			bumpAndLt()
			p.bump()
			eself = ExplicitSelf{Kind: SelfRegion, Lifetime: lt, Mut: MutMut}
		case isIsolatedPinConstSelf(skip + 1):
			bumpAndLt()
			p.bump()
			p.bump()
			eself = ExplicitSelf{Kind: SelfPinned, Lifetime: lt, Mut: MutNot}
		case isIsolatedPinMutSelf(skip + 1):
			bumpAndLt()
			p.bump()
			p.bump()
			eself = ExplicitSelf{Kind: SelfPinned, Lifetime: lt, Mut: MutMut}
		default:
			return nil
		}
		hi = p.token.Span
		ident = expectSelfIdent()
	case p.token.Kind == TokStar && (isIsolatedSelf(1) || p.lookAhead(1).IsMutability() && isIsolatedSelf(2)):
		p.fail(p.token.Span, "cannot pass `self` by raw pointer")
	case p.token.Kind == TokIdent && (isIsolatedSelf(0) || isIsolatedMutSelf(0)):
		m := MutNot
		if !isIsolatedSelf(0) {
			p.bump()
			m = MutMut
		}
		ident = expectSelfIdent()
		hi = p.prevToken.Span
		if p.eat(TokColon) {
			eself = ExplicitSelf{Kind: SelfExplicit, Ty: p.parseTy(), Mut: m}
		} else {
			eself = ExplicitSelf{Kind: SelfValue, Mut: m}
		}
	default:
		return nil
	}
	eself.Span = lo.To(hi)
	return paramFromSelf(eself, ident)
}

// paramFromSelf builds the parameter for a `self` parameter (rustc's
// Param::from_self).
func paramFromSelf(eself ExplicitSelf, ident base.Ident) *Param {
	sp := eself.Span.To(ident.Span)
	infer := &Ty{Kind: &TyImplicitSelf{}, Span: ident.Span}
	m := MutNot
	var ty *Ty
	switch eself.Kind {
	case SelfExplicit:
		m, ty = eself.Mut, eself.Ty
	case SelfValue:
		m, ty = eself.Mut, infer
	case SelfRegion:
		ty = &Ty{Kind: &TyRef{Lifetime: eself.Lifetime, Elem: infer, Mut: eself.Mut}, Span: sp}
	case SelfPinned:
		ty = &Ty{Kind: &TyPinnedRef{Lifetime: eself.Lifetime, Elem: infer, Mut: eself.Mut}, Span: sp}
	}
	return &Param{
		Pat:  &Pat{Kind: &PatIdent{Binding: BindingMode{Mut: m}, Ident: ident}, Span: sp},
		Ty:   ty,
		Span: sp,
	}
}

func (p *Parser) isNamedParam() bool {
	offset := 0
	switch {
	case p.token.Kind == TokOpenInvisible:
		if m, ok := p.token.IsMetaVarSeq(); ok && m.Tag == MetaVarPat {
			return p.checkNoexpectPastCloseDelim(TokColon)
		}
	case p.token.Kind == TokAnd || p.token.Kind == TokAndAnd:
		offset = 1
	case p.token.IsKeyword(KwMut):
		offset = 1
	}
	return p.lookAhead(offset).IsIdent() && p.lookAhead(offset+1).Kind == TokColon
}

// ---- visibility and misc (mod.rs) ----

func (p *Parser) parseVisibility() Visibility {
	var v Visibility
	if p.eatMV(MetaVarVis, func() { v = p.parseVisibility() }) {
		return v
	}
	if !p.eatKeyword(KwPub) {
		return Visibility{Span: shrinkLo(p.token.Span)}
	}
	lo := p.prevToken.Span
	if p.check(TokOpenParen) {
		if p.isKeywordAhead(1, KwIn) {
			p.bump()
			p.bump()
			path := p.parsePath(PathStyleMod)
			p.expect(TokCloseParen)
			return Visibility{Kind: VisRestricted, Path: &path, Span: lo.To(p.prevToken.Span)}
		}
		if p.lookAhead(2).Kind == TokCloseParen && p.isKeywordAhead(1, KwCrate, KwSuper, KwSelfLower) {
			p.bump()
			path := p.parsePath(PathStyleMod)
			p.expect(TokCloseParen)
			return Visibility{Kind: VisRestricted, Path: &path, Shorthand: true, Span: lo.To(p.prevToken.Span)}
		}
	}
	return Visibility{Kind: VisPublic, Span: lo}
}

func (p *Parser) parseRestriction() (RestrictionKind, base.Span) {
	lo := p.prevToken.Span
	p.expect(TokOpenParen)
	if p.eatKeyword(KwIn) {
		path := p.parsePath(PathStyleMod)
		p.expect(TokCloseParen)
		return RestrictionKind{Restricted: true, Path: &path}, lo.To(p.prevToken.Span)
	}
	if p.lookAhead(1).Kind == TokCloseParen && p.isKeywordAhead(0, KwCrate, KwSuper, KwSelfLower) {
		path := p.parsePath(PathStyleMod)
		p.expect(TokCloseParen)
		return RestrictionKind{Restricted: true, Path: &path, Shorthand: true}, lo.To(p.prevToken.Span)
	}
	p.fail(p.token.Span, "incorrect restriction")
	return RestrictionKind{}, base.Span{}
}

func (p *Parser) parseImplRestriction() ImplRestriction {
	if p.eatKeyword(KwImpl) {
		k, sp := p.parseRestriction()
		return ImplRestriction{Kind: k, Span: sp}
	}
	return ImplRestriction{Span: shrinkLo(p.token.Span)}
}

func (p *Parser) parseMutRestriction() MutRestriction {
	if p.eatKeyword(KwMut) {
		k, sp := p.parseRestriction()
		return MutRestriction{Kind: k, Span: sp}
	}
	return MutRestriction{Span: shrinkLo(p.token.Span)}
}

func (p *Parser) parseIdent() base.Ident {
	id, kind, ok := p.token.Ident()
	if !ok {
		p.fail(p.token.Span, "expected identifier, found %s", p.tokenDescr())
	}
	if identOfKindIsReserved(id.Name, kind, p.ed()) {
		p.fail(p.token.Span, "expected identifier, found keyword `%s`", id.Name)
	}
	p.bump()
	return id
}

// parseFieldName parses an identifier or an integer literal (tuple field).
func (p *Parser) parseFieldName() base.Ident {
	if p.token.IsIntegerLit() {
		l := p.token.Lit()
		if l.Suffix != "" {
			p.fail(p.token.Span, "suffixes on a tuple index are invalid")
		}
		p.bump()
		return base.Ident{Name: l.Symbol, Span: p.prevToken.Span}
	}
	return p.parseIdent()
}
