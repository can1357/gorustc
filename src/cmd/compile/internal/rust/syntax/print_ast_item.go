package syntax

import "cmd/compile/internal/rust/base"

// This file ports rustc_ast_pretty::pprust::state::item.

func (s *state) visibilityQualified(vis *Visibility, w string) string {
	return s.sub(func(t *state) { t.printVisibility(vis) }) + w
}

func (s *state) printForeignItem(item *ForeignItem) {
	s.p.hardbreakIfNotBOL()
	s.maybePrintComment(item.Span.Lo)
	s.printOuterAttributes(item.Attrs)
	switch k := item.Kind.(type) {
	case *Fn:
		s.printFnFull(&item.Vis, item.Attrs, k)
	case *StaticItem:
		mut := k.Mutability
		s.printItemConst(k.Ident, &mut, &Generics{}, k.Ty, k.Expr, k.Lazy, &item.Vis, k.Safety, Defaultness{},
			k.DefineOpaque, k.EiiImpl)
	case *TyAlias:
		s.printAssociatedType(k, &item.Vis)
	case *MacCall:
		s.printMac(k)
		if k.Args.NeedSemicolon() {
			s.p.word(";")
		}
	}
}

func (s *state) printItemConst(ident base.Ident, mutbl *Mutability, generics *Generics, ty *Ty, body *Expr, lazy *LazyBody,
	vis *Visibility, safety Safety, def Defaultness, defineOpaque []OpaquePath, eii *EiiImpl) {
	if body == nil {
		if _, e := s.forced(lazy); e != nil {
			body, lazy = e, nil
		}
	}
	s.printDefineOpaques(defineOpaque)
	if eii != nil {
		s.printEiiImpl(eii)
	}
	cb, ib := s.head("")
	s.printVisibility(vis)
	s.printSafety(safety)
	s.printDefaultness(def)
	leading := "const"
	if mutbl != nil {
		leading = "static"
		if *mutbl == MutMut {
			leading = "static mut"
		}
	}
	s.p.wordSpace(leading)
	s.printIdent(ident)
	s.printGenericParams(generics.Params)
	s.p.wordSpace(":")
	s.printType(ty)
	if body != nil || lazy != nil {
		s.p.spaceBreak()
	}
	s.p.end(ib)
	if body != nil {
		s.p.wordSpace("=")
		s.printExpr(body, fixupContext{})
	} else if lazy != nil {
		// An unforced body of a skeleton parse: its tokens.
		s.p.wordSpace("=")
		s.printTTs(lazy.Tokens)
	}
	s.printWhereClause(&generics.WhereClause)
	s.p.word(";")
	s.p.end(cb)
}

func (s *state) printAssociatedType(t *TyAlias, vis *Visibility) {
	cb, ib := s.head("")
	s.printVisibility(vis)
	s.printDefaultness(t.Defaultness)
	s.p.wordSpace("type")
	s.printIdent(t.Ident)
	s.printGenericParams(t.Generics.Params)
	if len(t.Bounds) > 0 {
		s.p.wordNbsp(":")
		s.printTypeBounds(t.Bounds)
	}
	s.printWhereClause(&t.Generics.WhereClause)
	if t.Ty != nil {
		s.p.spaceBreak()
		s.p.wordSpace("=")
		s.printType(t.Ty)
	}
	s.printWhereClause(&t.AfterWhereClause)
	s.p.word(";")
	s.p.end(ib)
	s.p.end(cb)
}

func (s *state) printItem(item *Item) {
	p := &s.p
	p.hardbreakIfNotBOL()
	s.maybePrintComment(item.Span.Lo)
	s.printOuterAttributes(item.Attrs)
	switch k := item.Kind.(type) {
	case *ItemExternCrate:
		cb, ib := s.head(s.visibilityQualified(&item.Vis, "extern crate"))
		if k.OrigName != "" {
			p.word(k.OrigName)
			p.spaceBreak()
			p.word("as")
			p.spaceBreak()
		}
		s.printIdent(k.Ident)
		p.word(";")
		p.end(ib)
		p.end(cb)
	case *ItemUse:
		s.printVisibility(&item.Vis)
		p.wordNbsp("use")
		s.printUseTree(&k.Tree)
		p.word(";")
	case *StaticItem:
		s.printSafety(k.Safety)
		mut := k.Mutability
		s.printItemConst(k.Ident, &mut, &Generics{}, k.Ty, k.Expr, k.Lazy, &item.Vis, Safety{}, Defaultness{},
			k.DefineOpaque, k.EiiImpl)
	case *ConstBlockItem:
		ib := p.ibox(ppIndentUnit)
		p.word("const")
		p.nbsp()
		cb := p.cbox(0)
		ib2 := p.ibox(0)
		s.printBlockWithAttrs(k.Block, nil, cb, ib2)
		p.end(ib)
	case *ConstItem:
		s.printItemConst(k.Ident, nil, &k.Generics, k.Ty, k.Body, k.Lazy, &item.Vis, Safety{}, k.Defaultness,
			k.DefineOpaque, nil)
	case *Fn:
		s.printFnFull(&item.Vis, item.Attrs, k)
	case *ItemMod:
		cb, ib := s.head(s.sub(func(t *state) {
			t.printVisibility(&item.Vis)
			t.printSafety(k.Safety)
			t.p.word("mod")
		}))
		s.printIdent(k.Ident)
		if k.Loaded {
			p.nbsp()
			s.bopen(ib)
			s.printInnerAttributes(item.Attrs)
			for _, it := range k.Items {
				s.printItem(it)
			}
			s.bclose(item.Span, len(item.Attrs) == 0 && len(k.Items) == 0, cb)
		} else {
			p.word(";")
			p.end(ib)
			p.end(cb)
		}
	case *ForeignMod:
		cb, ib := s.head(s.sub(func(t *state) {
			t.printSafety(k.Safety)
			t.p.word("extern")
		}))
		if k.Abi != nil {
			s.printTokenLiteral(k.Abi.AsTokenLit(), k.Abi.Span)
			p.nbsp()
		}
		s.bopen(ib)
		s.printInnerAttributes(item.Attrs)
		for _, fi := range k.Items {
			s.printForeignItem(fi)
		}
		s.bclose(item.Span, len(item.Attrs) == 0 && len(k.Items) == 0, cb)
	case *InlineAsm:
		cb, ib := s.head(s.visibilityQualified(&item.Vis, "global_asm!"))
		s.printInlineAsm(k)
		p.word(";")
		p.end(ib)
		p.end(cb)
	case *TyAlias:
		s.printAssociatedType(k, &item.Vis)
	case *ItemEnum:
		s.printEnumDef(&k.Def, &k.Generics, k.Ident, item.Span, &item.Vis)
	case *ItemStruct:
		cb, ib := s.head(s.visibilityQualified(&item.Vis, "struct"))
		s.printStruct(&k.Data, &k.Generics, k.Ident, item.Span, true, cb, ib)
	case *ItemUnion:
		cb, ib := s.head(s.visibilityQualified(&item.Vis, "union"))
		s.printStruct(&k.Data, &k.Generics, k.Ident, item.Span, true, cb, ib)
	case *Impl:
		cb, ib := s.head("")
		s.printVisibility(&item.Vis)
		implGenerics := func() {
			p.word("impl")
			if len(k.Generics.Params) == 0 {
				p.nbsp()
			} else {
				s.printGenericParams(k.Generics.Params)
				p.spaceBreak()
			}
		}
		if t := k.OfTrait; t != nil {
			s.printDefaultness(t.Defaultness)
			s.printConstness(k.Constness)
			s.printSafety(t.Safety)
			implGenerics()
			if t.Polarity.Negative {
				p.word("!")
			}
			s.printPath(&t.TraitRef.Path, false, 0)
			p.spaceBreak()
			p.wordSpace("for")
		} else {
			s.printConstness(k.Constness)
			implGenerics()
		}
		s.printType(k.SelfTy)
		s.printWhereClause(&k.Generics.WhereClause)
		p.spaceBreak()
		s.bopen(ib)
		s.printInnerAttributes(item.Attrs)
		for _, ai := range k.Items {
			s.printAssocItem(ai)
		}
		s.bclose(item.Span, len(item.Attrs) == 0 && len(k.Items) == 0, cb)
	case *Trait:
		cb, ib := s.head("")
		s.printVisibility(&item.Vis)
		s.printRestriction("impl", &k.ImplRestriction.Kind)
		s.printConstness(k.Constness)
		s.printSafety(k.Safety)
		if k.IsAuto {
			p.wordNbsp("auto")
		}
		p.wordNbsp("trait")
		s.printIdent(k.Ident)
		s.printGenericParams(k.Generics.Params)
		if len(k.Bounds) > 0 {
			p.wordNbsp(":")
			s.printTypeBounds(k.Bounds)
		}
		s.printWhereClause(&k.Generics.WhereClause)
		p.word(" ")
		s.bopen(ib)
		s.printInnerAttributes(item.Attrs)
		for _, ai := range k.Items {
			s.printAssocItem(ai)
		}
		s.bclose(item.Span, len(item.Attrs) == 0 && len(k.Items) == 0, cb)
	case *TraitAlias:
		cb, ib := s.head("")
		s.printVisibility(&item.Vis)
		s.printConstness(k.Constness)
		p.wordNbsp("trait")
		s.printIdent(k.Ident)
		s.printGenericParams(k.Generics.Params)
		p.nbsp()
		if len(k.Bounds) > 0 {
			p.wordNbsp("=")
			s.printTypeBounds(k.Bounds)
		}
		s.printWhereClause(&k.Generics.WhereClause)
		p.word(";")
		p.end(ib)
		p.end(cb)
	case *MacCall:
		s.printMac(k)
		if k.Args.NeedSemicolon() {
			p.word(";")
		}
	case *ItemMacroDef:
		s.printMacDef(&k.Def, k.Ident, item.Span, func() { s.printVisibility(&item.Vis) })
	case *Delegation:
		s.printDelegation(item.Attrs, &item.Vis, k.QSelf, &k.Path, nil, false, false, k.Body)
	case *DelegationMac:
		s.printDelegation(item.Attrs, &item.Vis, k.QSelf, &k.Prefix, k.Suffixes, !k.Glob, k.Glob, k.Body)
	case *TestBinderConstraints:
		p.word("test_binder_constraints!(/* pretty-printing not supported */)")
	default:
		base.Bugf("printItem: unexpected %T", item.Kind)
	}
}

func (s *state) printEnumDef(def *EnumDef, generics *Generics, ident base.Ident, span base.Span, vis *Visibility) {
	p := &s.p
	cb, ib := s.head(s.visibilityQualified(vis, "enum"))
	s.printIdent(ident)
	s.printGenericParams(generics.Params)
	s.printWhereClause(&generics.WhereClause)
	p.spaceBreak()
	s.bopen(ib)
	for _, v := range def.Variants {
		p.spaceIfNotBOL()
		s.maybePrintComment(v.Span.Lo)
		s.printOuterAttributes(v.Attrs)
		ib := p.ibox(0)
		s.printVariant(v)
		p.word(",")
		p.end(ib)
		s.maybePrintTrailingComment(v.Span, 0, false)
	}
	s.bclose(span, len(def.Variants) == 0, cb)
}

func (s *state) printVisibility(vis *Visibility) {
	switch vis.Kind {
	case VisPublic:
		s.p.wordNbsp("pub")
	case VisRestricted:
		path := s.sub(func(t *state) { t.printPath(vis.Path, false, 0) })
		if vis.Shorthand && (path == "crate" || path == "self" || path == "super") {
			s.p.wordNbsp("pub(" + path + ")")
		} else {
			s.p.wordNbsp("pub(in " + path + ")")
		}
	}
}

func (s *state) printRestriction(kw string, r *RestrictionKind) {
	if !r.Restricted {
		return
	}
	path := s.sub(func(t *state) { t.printPath(r.Path, false, 0) })
	if r.Shorthand {
		s.p.wordNbsp(kw + "(" + path + ")")
	} else {
		s.p.wordNbsp(kw + "(in " + path + ")")
	}
}

func (s *state) printDefaultness(d Defaultness) {
	if d.Kind == DefaultnessDefault {
		s.p.wordNbsp("default")
	}
}

func (s *state) printFieldMutRestriction(f *FieldDef) {
	if f.Extras != nil {
		s.printRestriction("mut", &f.Extras.MutRestriction.Kind)
	}
}

func (s *state) printStruct(def *VariantData, generics *Generics, ident base.Ident, span base.Span,
	printFinalizer bool, cb, ib ppBox) {
	p := &s.p
	s.printIdent(ident)
	s.printGenericParams(generics.Params)
	if def.Kind != VariantStruct {
		if def.Kind == VariantTuple {
			p.popen()
			s.commasep(ppInconsistent, len(def.Fields), func(i int) {
				f := def.Fields[i]
				s.maybePrintComment(f.Span.Lo)
				s.printOuterAttributes(f.Attrs)
				s.printVisibility(&f.Vis)
				s.printFieldMutRestriction(f)
				s.printType(f.Ty)
			})
			p.pclose()
		}
		s.printWhereClause(&generics.WhereClause)
		if printFinalizer {
			p.word(";")
		}
		p.end(ib)
		p.end(cb)
		return
	}
	s.printWhereClause(&generics.WhereClause)
	p.nbsp()
	s.bopen(ib)
	if len(def.Fields) > 0 {
		p.hardbreakIfNotBOL()
		for _, f := range def.Fields {
			p.hardbreakIfNotBOL()
			s.maybePrintComment(f.Span.Lo)
			s.printOuterAttributes(f.Attrs)
			s.printVisibility(&f.Vis)
			s.printFieldMutRestriction(f)
			s.printIdent(f.Ident)
			p.wordNbsp(":")
			s.printType(f.Ty)
			p.word(",")
		}
	}
	s.bclose(span, len(def.Fields) == 0, cb)
}

func (s *state) printVariant(v *Variant) {
	cb, ib := s.head("")
	s.printVisibility(&v.Vis)
	s.printStruct(&v.Data, &Generics{}, v.Ident, v.Span, false, cb, ib)
	if v.DisrExpr != nil {
		s.p.spaceBreak()
		s.p.wordSpace("=")
		s.printExpr(v.DisrExpr.Value, fixupContext{})
	}
}

func (s *state) printAssocItem(item *AssocItem) {
	s.p.hardbreakIfNotBOL()
	s.maybePrintComment(item.Span.Lo)
	s.printOuterAttributes(item.Attrs)
	switch k := item.Kind.(type) {
	case *Fn:
		s.printFnFull(&item.Vis, item.Attrs, k)
	case *ConstItem:
		s.printItemConst(k.Ident, nil, &k.Generics, k.Ty, k.Body, k.Lazy, &item.Vis, Safety{}, k.Defaultness,
			k.DefineOpaque, nil)
	case *TyAlias:
		s.printAssociatedType(k, &item.Vis)
	case *MacCall:
		s.printMac(k)
		if k.Args.NeedSemicolon() {
			s.p.word(";")
		}
	case *Delegation:
		s.printDelegation(item.Attrs, &item.Vis, k.QSelf, &k.Path, nil, false, false, k.Body)
	case *DelegationMac:
		s.printDelegation(item.Attrs, &item.Vis, k.QSelf, &k.Prefix, k.Suffixes, !k.Glob, k.Glob, k.Body)
	}
}

func (s *state) printDelegation(attrs []*Attribute, vis *Visibility, qself *QSelf, path *Path,
	suffixes []DelegationSuffix, list, glob bool, body *Block) {
	p := &s.p
	var cb, ib ppBox
	if body != nil {
		cb, ib = s.head("")
	}
	s.printVisibility(vis)
	p.wordNbsp("reuse")
	if qself != nil {
		s.printQPath(path, qself, false)
	} else {
		s.printPath(path, false, 0)
	}
	switch {
	case list:
		p.word("::")
		p.word("{")
		for i, sf := range suffixes {
			s.printIdent(sf.Ident)
			if sf.Rename.Name != "" {
				p.nbsp()
				p.wordNbsp("as")
				s.printIdent(sf.Rename)
			}
			if i != len(suffixes)-1 {
				p.wordSpace(",")
			}
		}
		p.word("}")
	case glob:
		p.word("::")
		p.word("*")
	}
	if body != nil {
		p.nbsp()
		s.printBlockWithAttrs(body, attrs, cb, ib)
	} else {
		p.word(";")
	}
}

func (s *state) printFnFull(vis *Visibility, attrs []*Attribute, f *Fn) {
	s.printDefineOpaques(f.DefineOpaque)
	if f.EiiImpl != nil {
		s.printEiiImpl(f.EiiImpl)
	}
	body := f.Body
	if body == nil {
		body, _ = s.forced(f.Lazy)
	}
	var cb, ib ppBox
	if body != nil {
		cb, ib = s.head("")
	}
	s.printVisibility(vis)
	s.printDefaultness(f.Defaultness)
	ident := f.Ident
	s.printFn(f.Sig.Decl, f.Sig.Header, &ident, &f.Generics)
	if f.Contract != nil {
		s.p.nbsp()
		s.printContract(f.Contract)
	}
	switch {
	case body != nil:
		s.p.nbsp()
		s.printBlockWithAttrs(body, attrs, cb, ib)
	case f.Lazy != nil:
		// An unforced body of a skeleton parse: its tokens.
		s.p.nbsp()
		s.printTTs(f.Lazy.Tokens)
	default:
		s.p.word(";")
	}
}

func (s *state) printEiiImpl(e *EiiImpl) {
	s.p.word("#[")
	if e.ImplSafety.Kind == SafetyUnsafe {
		s.p.word("unsafe")
		s.p.popen()
	}
	s.printPath(&e.EiiMacroPath, false, 0)
	if e.ImplSafety.Kind == SafetyUnsafe {
		s.p.pclose()
	}
	s.p.word("]")
	s.p.hardbreak()
}

func (s *state) printDefineOpaques(d []OpaquePath) {
	if d != nil {
		s.p.word("#[define_opaque(")
		for i := range d {
			if i != 0 {
				s.p.wordSpace(",")
			}
			s.printPath(&d[i].Path, false, 0)
		}
		s.p.word(")]")
	}
	s.p.hardbreakIfNotBOL()
}

func (s *state) printContract(c *FnContract) {
	if c.Requires != nil {
		s.p.word("rustc_requires")
		s.p.popen()
		s.printExpr(c.Requires, fixupContext{})
		s.p.pclose()
	}
	if c.Ensures != nil {
		s.p.word("rustc_ensures")
		s.p.popen()
		s.printExpr(c.Ensures, fixupContext{})
		s.p.pclose()
	}
}

func (s *state) printFn(decl *FnDecl, header FnHeader, ident *base.Ident, generics *Generics) {
	s.printFnHeaderInfo(&header)
	if ident != nil {
		s.p.nbsp()
		s.printIdent(*ident)
	}
	s.printGenericParams(generics.Params)
	s.printFnParamsAndRet(decl, false)
	s.printWhereClause(&generics.WhereClause)
}

func (s *state) printFnParamsAndRet(decl *FnDecl, isClosure bool) {
	open, close := "(", ")"
	if isClosure {
		open, close = "|", "|"
	}
	s.p.word(open)
	s.commasep(ppInconsistent, len(decl.Inputs), func(i int) { s.printParam(decl.Inputs[i], isClosure) })
	s.p.word(close)
	s.printFnRetTy(&decl.Output)
}

func (s *state) printWhereClause(w *WhereClause) {
	if len(w.Predicates) == 0 && !w.HasWhereToken {
		return
	}
	s.p.spaceBreak()
	s.p.wordSpace("where")
	for i, pr := range w.Predicates {
		if i != 0 {
			s.p.wordSpace(",")
		}
		s.printWherePredicate(pr)
	}
}

func (s *state) printWherePredicate(pr *WherePredicate) {
	s.printOuterAttributes(pr.Attrs)
	switch k := pr.Kind.(type) {
	case *WhereBoundPredicate:
		s.printWhereBoundPredicate(k)
	case *WhereRegionPredicate:
		s.printLifetime(&k.Lifetime)
		s.p.word(":")
		if len(k.Bounds) > 0 {
			s.p.nbsp()
			s.printLifetimeBounds(k.Bounds)
		}
	}
}

func (s *state) printWhereBoundPredicate(w *WhereBoundPredicate) {
	s.printFormalGenericParams(w.BoundGenericParams)
	s.printType(w.BoundedTy)
	s.p.word(":")
	if len(w.Bounds) > 0 {
		s.p.nbsp()
		s.printTypeBounds(w.Bounds)
	}
}

func (s *state) printUseTree(t *UseTree) {
	p := &s.p
	switch t.Kind {
	case UseTreeSimple:
		s.printPath(&t.Prefix, false, 0)
		if t.Rename.Name != "" {
			p.nbsp()
			p.wordNbsp("as")
			s.printIdent(t.Rename)
		}
	case UseTreeGlob:
		if len(t.Prefix.Segments) > 0 {
			s.printPath(&t.Prefix, false, 0)
			p.word("::")
		}
		p.word("*")
	case UseTreeNested:
		if len(t.Prefix.Segments) > 0 {
			s.printPath(&t.Prefix, false, 0)
			p.word("::")
		}
		items := t.Nested
		switch {
		case len(items) == 0:
			p.word("{}")
		case len(items) == 1 && !(len(items[0].Tree.Prefix.Segments) > 0 &&
			items[0].Tree.Prefix.Segments[0].Ident.Name == KwSelfLower):
			s.printUseTree(&items[0].Tree)
		default:
			cb := p.cbox(ppIndentUnit)
			p.word("{")
			p.zerobreak()
			ib := p.ibox(0)
			for i := range items {
				s.printUseTree(&items[i].Tree)
				if i != len(items)-1 {
					p.word(",")
					if items[i].Tree.Kind == UseTreeNested {
						p.hardbreak()
					} else {
						p.spaceBreak()
					}
				}
			}
			p.end(ib)
			p.trailingComma()
			p.offset(-ppIndentUnit)
			p.word("}")
			p.end(cb)
		}
	}
}
