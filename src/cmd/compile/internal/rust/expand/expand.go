package expand

import (
	"errors"
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/builtinmac"
	"cmd/compile/internal/rust/syntax"
)

// This file ports MacroExpander from expand.rs: the expansion fixpoint
// loop, the expansion of one invocation for every extension kind, and the
// parsing of macro output by position.

// macroExpander is rustc's MacroExpander. A monotonic expander assigns
// NodeIds and integrates fragments into the resolver; a non-monotonic one
// (eager expansion of builtin macro arguments) does neither.
type macroExpander struct {
	cx        *ExtCtxt
	monotonic bool
}

// pendingInvoc is an invocation with its extension once resolved.
type pendingInvoc struct {
	invoc *Invocation
	ext   *SyntaxExtension
}

// expnFragment is an expanded fragment waiting to replace its placeholder.
type expnFragment struct {
	expn base.ExpnId
	frag *AstFragment
}

// expandCrate is rustc's `MacroExpander::expand_crate`.
func (e *macroExpander) expandCrate(krate *syntax.Crate) *syntax.Crate {
	cx := e.cx
	// Module paths derive from the root's local name (as given on the
	// command line), like rustc's `expand_crate`.
	filePath := cx.krate.RootFileName
	if filePath == "" {
		filePath = cx.krate.RootFile
	}
	if f := cx.Sess.SourceMap.File(krate.Spans.InnerSpan.Lo); f != nil && !krate.Spans.InnerSpan.IsDummy() {
		filePath = cx.localName(f)
	}
	dir := parentPath(filePath)
	cx.rootPath = dir
	cx.current.Module = &ModuleData{
		ModPath:       []base.Ident{{Name: cx.krate.Name}},
		FilePathStack: []string{filePath},
		DirPath:       dir,
	}
	if e.monotonic {
		cx.startPrefetch(krate.Items, dir)
	}
	f := e.fullyExpandFragment(AstFragment{Kind: builtinmac.FragCrate, Crate: krate})
	if e.monotonic && f.Crate.ID != syntax.CrateNodeId {
		base.Bugf("crate root got NodeId %d, want %d", f.Crate.ID, syntax.CrateNodeId)
	}
	return f.Crate
}

// fullyExpandFragment recursively expands all macro invocations in input
// (rustc's `fully_expand_fragment`).
func (e *macroExpander) fullyExpandFragment(input AstFragment) AstFragment {
	cx := e.cx
	origExpansion := cx.current
	origForce := cx.forceMode

	// Collect all macro invocations and replace them with placeholders.
	fragWithPlaceholders, invocations := e.collectInvocations(input, nil)

	// Resolving all imports now lets most imported macros resolve at once.
	e.resolveImports()

	slices.Reverse(invocations)
	var expanded [][]expnFragment
	nexpanded := 0
	var undetermined []pendingInvoc
	progress, force := false, !e.monotonic
	for {
		if len(invocations) == 0 {
			e.resolveImports()
			if len(undetermined) == 0 {
				break
			}
			invocations, undetermined = undetermined, nil
			force = !progress
			progress = false
			continue
		}
		pi := invocations[len(invocations)-1]
		invocations = invocations[:len(invocations)-1]
		invoc, ext := pi.invoc, pi.ext

		if ext == nil {
			root := origExpansion.ID
			if e.monotonic {
				root = invoc.ExpansionData.ID
			}
			var err error
			ext, err = cx.Resolver.ResolveMacroInvocation(invoc, root, force)
			if errors.Is(err, ErrIndeterminate) {
				if force {
					abort(errorf(invoc.Span(), "cannot determine resolution for the macro"))
				}
				undetermined = append(undetermined, pendingInvoc{invoc: invoc})
				continue
			}
			checkErr(err)
			if len(ext.AllowInternalUnstable) > 0 {
				cx.allowUnstable[invoc.ExpansionData.ID] = ext.AllowInternalUnstable
			}
		}

		depth := invoc.ExpansionData.Depth - origExpansion.Depth
		expnID := invoc.ExpansionData.ID
		cx.current = invoc.ExpansionData
		cx.forceMode = force

		fragmentKind := invoc.FragmentKind
		frag, retry := e.expandInvoc(invoc, ext)
		if retry {
			if force {
				base.Bugf("expansion entered force mode but is still stuck at %v", invoc.Span())
			}
			undetermined = append(undetermined, pendingInvoc{invoc: invoc, ext: ext})
			continue
		}

		var deriveInvocs []pendingInvoc
		var derivePlaceholders []syntax.NodeId
		if derives, ok := cx.Resolver.TakeDeriveResolutions(expnID); ok {
			deriveInvocs = make([]pendingInvoc, 0, len(derives))
			derivePlaceholders = make([]syntax.NodeId, 0, len(derives))
			for _, d := range derives {
				id := base.FreshExpn()
				data := cx.current
				data.ID = id
				deriveInvocs = append(deriveInvocs, pendingInvoc{invoc: &Invocation{
					Kind:          InvocationKind{Tag: InvocDerive, Path: d.Path, Item: d.Item, IsConst: d.IsConst},
					FragmentKind:  fragmentKind,
					ExpansionData: data,
				}})
				derivePlaceholders = append(derivePlaceholders, PlaceholderFromExpnId(id))
			}
		}
		expandedFrag, collected := e.collectInvocations(frag, derivePlaceholders)
		// Derives of this invocation expand before the invocations
		// collected from its output.
		deriveInvocs = append(deriveInvocs, collected...)

		progress = true
		if len(expanded) < depth {
			expanded = append(expanded, nil)
		}
		expanded[depth-1] = append(expanded[depth-1], expnFragment{expn: expnID, frag: &expandedFrag})
		nexpanded++
		for i := len(deriveInvocs) - 1; i >= 0; i-- {
			invocations = append(invocations, deriveInvocs[i])
		}
	}

	cx.current = origExpansion
	cx.forceMode = origForce

	// Incorporate the expanded macros into the input fragment.
	pe := &placeholderExpander{expanded: make(map[syntax.NodeId]*AstFragment, nexpanded)}
	for d := len(expanded) - 1; d >= 0; d-- {
		level := expanded[d]
		for i := len(level) - 1; i >= 0; i-- {
			pe.add(PlaceholderFromExpnId(level[i].expn), level[i].frag)
		}
	}
	mutVisitFragment(&fragWithPlaceholders, pe)
	return fragWithPlaceholders
}

func (e *macroExpander) resolveImports() {
	if e.monotonic {
		e.cx.Resolver.ResolveImports()
	}
}

// collectInvocations collects the invocations of fragment and replaces
// them by placeholders, appends placeholders for extra, and lets the
// resolver integrate the fragment (rustc's `collect_invocations`).
func (e *macroExpander) collectInvocations(fragment AstFragment, extra []syntax.NodeId) (AstFragment, []pendingInvoc) {
	cx := e.cx
	// `$crate`s in the fragment are resolved for pretty-printing.
	cx.Resolver.ResolveDollarCrates()
	c := &invocationCollector{cx: cx, monotonic: e.monotonic}
	mutVisitFragment(&fragment, c)
	if len(extra) > 0 {
		addPlaceholders(&fragment, extra)
	}
	if e.monotonic {
		cx.Resolver.VisitAstFragmentWithPlaceholders(cx.current.ID, &fragment)
	}
	return fragment, c.invocations
}

// expandInvoc expands one resolved invocation (rustc's `expand_invoc`).
// retry reports that the expansion is indeterminate and must be retried.
func (e *macroExpander) expandInvoc(invoc *Invocation, ext *SyntaxExtension) (frag AstFragment, retry bool) {
	cx := e.cx
	limit := cx.RecursionLimit
	if cx.reduced {
		limit = cx.reducedLimit
	}
	if cx.current.Depth > limit {
		descr := cx.current.ID.ExpnData().Kind.Descr()
		abort(errorf(cx.current.ID.CallSite(), "recursion limit reached while expanding `%s`", descr))
	}

	kind, span := invoc.FragmentKind, invoc.Span()
	k := &invoc.Kind
	ek := &ext.Kind
	switch k.Tag {
	case InvocBang:
		mac := k.Mac
		switch {
		case ek.Tag == ExtBang:
			ts := cx.expandBangTokens(ek, span, mac.Args.Tokens)
			return cx.parseAstFragmentChecked(ts, kind, &mac.Path, span), false
		case ek.Tag == ExtAstBang:
			res, err := ek.Builtin.Bang(builtinmac.NewExtCtxt(cx), span, mac.Args.Tokens)
			if errors.Is(err, builtinmac.ErrRetry) {
				return AstFragment{}, true
			}
			checkErr(err)
			f, ok, err := res.Make(kind)
			checkErr(err)
			if !ok {
				abort(e.wrongFragmentKind(kind, mac, span))
			}
			return f, false
		case ek.Tag == ExtMacroRules && ek.MacroRules.Kinds()&MacroKindsBang != 0:
			ts, _, err := ek.MacroRules.Expand(&cx.mbeEnv, cx.current.ID, span, mac.Args.Tokens)
			checkErr(err)
			f, err := cx.parserAnyMacroMake(ts, kind, span)
			checkErr(err)
			return f, false
		}
	case InvocAttr:
		attr := k.Attr
		item := k.Item
		switch {
		case ek.Tag == ExtAttr || (ek.Tag == ExtMacroRules && ek.MacroRules.Kinds()&MacroKindsAttr != 0):
			tokens := cx.attrTargetTokens(attr, &item)
			ai := &attr.Normal.Item
			inner := attrInnerTokens(ai)
			if ai.Args.Kind == syntax.AttrArgsEq {
				abort(errorf(span, "key-value macro attributes are not supported"))
			}
			var out syntax.TokenStream
			switch {
			case ek.Tag == ExtMacroRules:
				ts, _, err := ek.MacroRules.ExpandAttr(&cx.mbeEnv, cx.current.ID, span,
					ai.Unsafety.Kind == syntax.SafetyUnsafe, inner, tokens)
				checkErr(err)
				out = ts
			case ek.ProcMacro != nil:
				out = cx.runProcMacro(ek.ProcMacro, tokens, inner, span, spliceKindOf(&item))
			case ek.Builtin != nil:
				ts, err := ek.Builtin.TokenAttr(builtinmac.NewExtCtxt(cx), span, inner, tokens)
				checkErr(err)
				out = ts
			default:
				base.Bugf("attribute extension without expander")
			}
			return cx.parseAstFragmentChecked(out, kind, &ai.Path, span), false
		case ek.Tag == ExtAstAttr:
			meta, ok := attr.Meta()
			if !ok {
				abort(errorf(attr.Span, "malformed `%s` attribute input", syntax.PathToString(&attr.Normal.Item.Path, nil)))
			}
			meta.Unsafety = attr.Normal.Item.Unsafety
			items, err := ek.Builtin.Attr(builtinmac.NewExtCtxt(cx), span, meta, item, false)
			if errors.Is(err, builtinmac.ErrRetry) {
				return AstFragment{}, true
			}
			checkErr(err)
			if (kind == builtinmac.FragExpr || kind == builtinmac.FragMethodReceiverExpr) && len(items) == 0 {
				abort(errorf(span, "removing an expression is not supported in this position"))
			}
			return expectFromAnnotatables(kind, items), false
		case ek.Tag == ExtNonMacroAttr:
			cx.expandedInertAttrs[attr.ID] = struct{}{}
			insertAttr(&item, k.Pos, attr)
			return expectFromAnnotatables(kind, []Annotatable{item}), false
		}
	case InvocDerive:
		item := k.Item
		switch {
		case ek.Tag == ExtDerive || ek.Tag == ExtAstDerive:
			meta := &syntax.MetaItem{Path: k.Path, Kind: syntax.MetaItemKind{Kind: syntax.MetaWord}, Span: span}
			switch {
			case ek.ProcMacro != nil:
				return expectFromAnnotatables(kind, cx.expandDeriveProcMacro(ek.ProcMacro, span, item)), false
			case ek.Builtin != nil:
				items, err := ek.Builtin.Attr(builtinmac.NewExtCtxt(cx), span, meta, item, k.IsConst)
				if errors.Is(err, builtinmac.ErrRetry) {
					return AstFragment{}, true
				}
				checkErr(err)
				return expectFromAnnotatables(kind, items), false
			}
			// DummyDerive.
			return expectFromAnnotatables(kind, nil), false
		case ek.Tag == ExtMacroRules && ek.MacroRules.Kinds()&MacroKindsDerive != 0:
			if k.IsConst {
				abort(errorf(span, "macro `derive` does not support const derives"))
			}
			body := cx.annotatableTokens(&item)
			ts, _, err := ek.MacroRules.ExpandDerive(&cx.mbeEnv, cx.current.ID, span, body)
			checkErr(err)
			return cx.parseAstFragmentChecked(ts, kind, &k.Path, span), false
		}
	case InvocGlobDelegation:
		deleg := k.AssocItem.Kind.(*syntax.DelegationMac)
		var suffixes []syntax.DelegationSuffix
		switch ek.Tag {
		case ExtGlobDelegation:
			g := ek.GlobDelegation
			s, err := cx.Resolver.GlobDelegationSuffixes(g.TraitDefID, g.ImplDefID, g.StarSpan)
			switch {
			case errors.Is(err, ErrIndeterminate) && cx.forceMode:
			case errors.Is(err, ErrIndeterminate):
				return AstFragment{}, true
			default:
				checkErr(err)
				suffixes = s
			}
		case ExtBang:
			abort(errorf(span, "expanded a dummy glob delegation"))
		}
		if len(suffixes) == 0 {
			abort(errorf(k.AssocItem.Span, "empty glob delegation is not supported"))
		}
		ctxt := syntax.AssocInherentImpl
		if k.OfTrait {
			ctxt = syntax.AssocTraitImpl
		}
		items := buildSingleDelegations(deleg, k.AssocItem.Attrs, k.AssocItem.Vis, suffixes, k.AssocItem.Span,
			syntax.DelegationSource{Kind: syntax.DelegationGlob})
		anns := make([]Annotatable, len(items))
		for i, d := range items {
			anns[i] = Annotatable{Kind: builtinmac.AnnAssocItem, AssocCtxt: ctxt,
				AssocItem: &syntax.AssocItem{Attrs: d.attrs, Span: d.span, Vis: d.vis, Kind: d.deleg}}
		}
		return expectFromAnnotatables(kind, anns), false
	}
	base.Bugf("extension kind %d cannot expand invocation kind %d", ek.Tag, k.Tag)
	return AstFragment{}, false
}

// wrongFragmentKind is rustc's `error_wrong_fragment_kind`.
func (e *macroExpander) wrongFragmentKind(kind AstFragmentKind, mac *syntax.MacCall, span base.Span) error {
	return errorf(span, "non-%s macro in %s position: %s", kind.Name(), kind.Name(),
		syntax.PathToString(&mac.Path, e.cx.editionOf))
}

// expandBangTokens runs a token-based function-like macro.
func (cx *ExtCtxt) expandBangTokens(ek *SyntaxExtensionKind, span base.Span, ts syntax.TokenStream) syntax.TokenStream {
	switch {
	case ek.ProcMacro != nil:
		return cx.runProcMacro(ek.ProcMacro, ts, syntax.TokenStream{}, span, spliceNone)
	case ek.Builtin != nil:
		out, err := ek.Builtin.TokenBang(builtinmac.NewExtCtxt(cx), span, ts)
		checkErr(err)
		return out
	}
	abort(errorf(span, "expanded a dummy bang macro"))
	return syntax.TokenStream{}
}

// attrInnerTokens is rustc's `AttrArgs::inner_tokens`.
func attrInnerTokens(ai *syntax.AttrItem) syntax.TokenStream {
	if ai.Args.Kind == syntax.AttrArgsDelimited {
		return ai.Args.Delim.Tokens
	}
	return syntax.TokenStream{}
}

// insertAttr inserts attr at position pos of the attributes of a.
func insertAttr(a *Annotatable, pos int, attr *syntax.Attribute) {
	p := annotatableAttrs(a)
	*p = slices.Insert(slices.Clip(*p), pos, attr)
}

// annotatableAttrs returns a pointer to the attribute list of a.
func annotatableAttrs(a *Annotatable) *[]*syntax.Attribute {
	switch a.Kind {
	case builtinmac.AnnItem:
		return &a.Item.Attrs
	case builtinmac.AnnAssocItem:
		return &a.AssocItem.Attrs
	case builtinmac.AnnForeignItem:
		return &a.ForeignItem.Attrs
	case builtinmac.AnnStmt:
		return stmtAttrs(a.Stmt)
	case builtinmac.AnnExpr:
		return &a.Expr.Attrs
	case builtinmac.AnnArm:
		return &a.Arm.Attrs
	case builtinmac.AnnExprField:
		return &a.ExprField.Attrs
	case builtinmac.AnnPatField:
		return &a.PatField.Attrs
	case builtinmac.AnnGenericParam:
		return &a.GenericParam.Attrs
	case builtinmac.AnnParam:
		return &a.Param.Attrs
	case builtinmac.AnnFieldDef:
		return &a.FieldDef.Attrs
	case builtinmac.AnnVariant:
		return &a.Variant.Attrs
	case builtinmac.AnnWherePredicate:
		return &a.WherePredicate.Attrs
	}
	return &a.Crate.Attrs
}

// stmtAttrs returns a pointer to the attributes of a statement's kind
// (rustc's HasAttrs for Stmt), or a pointer to an empty list.
func stmtAttrs(s *syntax.Stmt) *[]*syntax.Attribute {
	switch k := s.Kind.(type) {
	case *syntax.Local:
		return &k.Attrs
	case *syntax.StmtItem:
		return &k.Item.Attrs
	case *syntax.StmtExpr:
		return &k.Expr.Attrs
	case *syntax.StmtSemi:
		return &k.Expr.Attrs
	case *syntax.MacCallStmt:
		return &k.Attrs
	}
	return new([]*syntax.Attribute)
}

// parseAstFragment parses macro output in position kind (rustc's
// `parse_ast_fragment`).
func parseAstFragment(p *syntax.Parser, kind AstFragmentKind) (AstFragment, error) {
	f := AstFragment{Kind: kind}
	var err error
	switch kind {
	case builtinmac.FragItems:
		for {
			it, err := p.ParseItem()
			if err != nil {
				return f, err
			}
			if it == nil {
				break
			}
			f.Items = append(f.Items, it)
		}
	case builtinmac.FragTraitItems:
		f.AssocItems, err = p.ParseTraitItemsToEOF()
	case builtinmac.FragImplItems, builtinmac.FragTraitImplItems:
		f.AssocItems, err = p.ParseImplItemsToEOF()
	case builtinmac.FragForeignItems:
		f.ForeignItems, err = p.ParseForeignItemsToEOF()
	case builtinmac.FragStmts:
		for !p.AtEOF() {
			s, err := p.ParseFullStmt()
			if err != nil {
				return f, err
			}
			if s == nil {
				break
			}
			f.Stmts = append(f.Stmts, s)
		}
	case builtinmac.FragExpr, builtinmac.FragMethodReceiverExpr:
		f.Expr, err = p.ParseExpr()
	case builtinmac.FragOptExpr:
		if !p.AtEOF() {
			f.Expr, err = p.ParseExpr()
		}
	case builtinmac.FragTy:
		f.Ty, err = p.ParseTy()
	case builtinmac.FragPat:
		f.Pat, err = p.ParsePatAllowTopGuard()
	case builtinmac.FragCrate:
		f.Crate, err = p.ParseCrate()
	default:
		base.Bugf("unexpected AST fragment kind %s for macro output", kind.Name())
	}
	return f, err
}

// ensureCompleteParse is rustc's `ensure_complete_parse`.
func ensureCompleteParse(p *syntax.Parser, macroPath *syntax.Path, kindName string, span base.Span, ed syntax.EditionFunc) error {
	if p.AtEOF() {
		return nil
	}
	return errorf(p.Token().Span.WithCtxt(base.RootCtxt), "macro expansion ignores %s and any tokens following (the usage of `%s!` is likely invalid in %s context)",
		syntax.TokenKindString(p.Token()), syntax.PathToString(macroPath, ed), kindName)
}

// parseAstFragmentChecked is rustc's `MacroExpander::parse_ast_fragment`:
// the output of a token-based macro parsed in position kind.
func (cx *ExtCtxt) parseAstFragmentChecked(ts syntax.TokenStream, kind AstFragmentKind, path *syntax.Path, span base.Span) AstFragment {
	p := syntax.NewParser(cx.Sess, ts)
	f, err := parseAstFragment(p, kind)
	if err != nil {
		abort(annotateErrWithKind(err, kind, span))
	}
	checkErr(ensureCompleteParse(p, path, kind.Name(), span, cx.editionOf))
	return f
}

// annotateErrWithKind gives a parse error of macro output the
// invocation's span when it has none.
func annotateErrWithKind(err error, kind AstFragmentKind, span base.Span) error {
	if pe, ok := err.(*syntax.ParseError); ok && pe.Span.IsDummy() {
		pe.Span = span
	}
	return err
}

// parserAnyMacroMake is rustc's `ParserAnyMacro::make`: macro_rules output
// parsed in position kind. A trailing `;` after an expression is allowed.
func (cx *ExtCtxt) parserAnyMacroMake(ts syntax.TokenStream, kind AstFragmentKind, siteSpan base.Span) (AstFragment, error) {
	p := syntax.NewParser(cx.Sess, ts)
	f, err := parseAstFragment(p, kind)
	if err != nil {
		return f, annotateErrWithKind(err, kind, siteSpan)
	}
	if kind == builtinmac.FragExpr && p.Check(syntax.TokSemi) {
		p.Bump()
	}
	if !p.AtEOF() {
		path := syntax.Path{Span: siteSpan}
		if d := cx.current.ID; d != base.RootExpn {
			path = syntax.PathFromIdent(base.Ident{Name: cx.current.ID.ExpnData().Kind.Name, Span: siteSpan})
		}
		return f, ensureCompleteParse(p, &path, kind.Name(), siteSpan, cx.editionOf)
	}
	return f, nil
}

// expandDeriveProcMacro is rustc's `DeriveProcMacro::expand`.
func (cx *ExtCtxt) expandDeriveProcMacro(pm *ProcMacro, span base.Span, item Annotatable) []Annotatable {
	isStmt := item.Kind == builtinmac.AnnStmt
	input := cx.annotatableTokens(&item)
	out := cx.runProcMacro(pm, input, syntax.TokenStream{}, span, spliceNone)
	p := syntax.NewParser(cx.Sess, out)
	var items []Annotatable
	for {
		it, err := p.ParseItem()
		if err != nil {
			abort(errorf(span, "proc-macro derive produced unparsable tokens: %v", err))
		}
		if it == nil {
			break
		}
		if isStmt {
			items = append(items, builtinmac.StmtAnnotatable(&syntax.Stmt{Span: span, Kind: &syntax.StmtItem{Item: it}}))
		} else {
			items = append(items, builtinmac.ItemAnnotatable(it))
		}
	}
	if !p.AtEOF() {
		abort(errorf(span, "proc-macro derive produced unparsable tokens"))
	}
	return items
}
