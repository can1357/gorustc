package expand

import (
	"slices"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/builtinmac"
	"cmd/compile/internal/rust/syntax"
)

// This file ports InvocationCollector from expand.rs: the visitor that
// processes `cfg`/`cfg_attr`, replaces macro invocations by placeholders,
// loads out-of-line modules and assigns NodeIds.

// invocationCollector is rustc's InvocationCollector.
type invocationCollector struct {
	syntax.DefaultMutVisitor
	cx          *ExtCtxt
	invocations []pendingInvoc
	monotonic   bool
}

// collNode is rustc's InvocationCollectorNode for the nodes handled by
// flat_map_node: list elements and statements.
type collNode interface {
	attrs() *[]*syntax.Attribute
	fragKind() AstFragmentKind
	annotatable() Annotatable
	// macCall returns the invocation of a macro node and whether its
	// output gets the invocation's semicolon.
	macCall() (mac *syntax.MacCall, addSemi bool, ok bool)
}

type itemNode struct{ n *syntax.Item }
type assocNode struct {
	n    *syntax.AssocItem
	ctxt syntax.AssocCtxt
}
type foreignNode struct{ n *syntax.ForeignItem }
type variantNode struct{ n *syntax.Variant }
type fieldDefNode struct{ n *syntax.FieldDef }
type patFieldNode struct{ n *syntax.PatField }
type exprFieldNode struct{ n *syntax.ExprField }
type paramNode struct{ n *syntax.Param }
type genericParamNode struct{ n *syntax.GenericParam }
type armNode struct{ n *syntax.Arm }
type wherePredNode struct{ n *syntax.WherePredicate }
type stmtNode struct{ n *syntax.Stmt }
type optExprNode struct{ n *syntax.Expr }

func (x itemNode) attrs() *[]*syntax.Attribute         { return &x.n.Attrs }
func (x assocNode) attrs() *[]*syntax.Attribute        { return &x.n.Attrs }
func (x foreignNode) attrs() *[]*syntax.Attribute      { return &x.n.Attrs }
func (x variantNode) attrs() *[]*syntax.Attribute      { return &x.n.Attrs }
func (x fieldDefNode) attrs() *[]*syntax.Attribute     { return &x.n.Attrs }
func (x patFieldNode) attrs() *[]*syntax.Attribute     { return &x.n.Attrs }
func (x exprFieldNode) attrs() *[]*syntax.Attribute    { return &x.n.Attrs }
func (x paramNode) attrs() *[]*syntax.Attribute        { return &x.n.Attrs }
func (x genericParamNode) attrs() *[]*syntax.Attribute { return &x.n.Attrs }
func (x armNode) attrs() *[]*syntax.Attribute          { return &x.n.Attrs }
func (x wherePredNode) attrs() *[]*syntax.Attribute    { return &x.n.Attrs }
func (x stmtNode) attrs() *[]*syntax.Attribute         { return stmtAttrs(x.n) }
func (x optExprNode) attrs() *[]*syntax.Attribute      { return &x.n.Attrs }

func (itemNode) fragKind() AstFragmentKind         { return builtinmac.FragItems }
func (x assocNode) fragKind() AstFragmentKind      { return fragKindOfAssocCtxt(x.ctxt) }
func (foreignNode) fragKind() AstFragmentKind      { return builtinmac.FragForeignItems }
func (variantNode) fragKind() AstFragmentKind      { return builtinmac.FragVariants }
func (fieldDefNode) fragKind() AstFragmentKind     { return builtinmac.FragFieldDefs }
func (patFieldNode) fragKind() AstFragmentKind     { return builtinmac.FragPatFields }
func (exprFieldNode) fragKind() AstFragmentKind    { return builtinmac.FragExprFields }
func (paramNode) fragKind() AstFragmentKind        { return builtinmac.FragParams }
func (genericParamNode) fragKind() AstFragmentKind { return builtinmac.FragGenericParams }
func (armNode) fragKind() AstFragmentKind          { return builtinmac.FragArms }
func (wherePredNode) fragKind() AstFragmentKind    { return builtinmac.FragWherePredicates }
func (stmtNode) fragKind() AstFragmentKind         { return builtinmac.FragStmts }
func (optExprNode) fragKind() AstFragmentKind      { return builtinmac.FragOptExpr }

func (x itemNode) annotatable() Annotatable { return builtinmac.ItemAnnotatable(x.n) }
func (x assocNode) annotatable() Annotatable {
	return Annotatable{Kind: builtinmac.AnnAssocItem, AssocItem: x.n, AssocCtxt: x.ctxt}
}
func (x foreignNode) annotatable() Annotatable {
	return Annotatable{Kind: builtinmac.AnnForeignItem, ForeignItem: x.n}
}
func (x variantNode) annotatable() Annotatable {
	return Annotatable{Kind: builtinmac.AnnVariant, Variant: x.n}
}
func (x fieldDefNode) annotatable() Annotatable {
	return Annotatable{Kind: builtinmac.AnnFieldDef, FieldDef: x.n}
}
func (x patFieldNode) annotatable() Annotatable {
	return Annotatable{Kind: builtinmac.AnnPatField, PatField: x.n}
}
func (x exprFieldNode) annotatable() Annotatable {
	return Annotatable{Kind: builtinmac.AnnExprField, ExprField: x.n}
}
func (x paramNode) annotatable() Annotatable {
	return Annotatable{Kind: builtinmac.AnnParam, Param: x.n}
}
func (x genericParamNode) annotatable() Annotatable {
	return Annotatable{Kind: builtinmac.AnnGenericParam, GenericParam: x.n}
}
func (x armNode) annotatable() Annotatable { return Annotatable{Kind: builtinmac.AnnArm, Arm: x.n} }
func (x wherePredNode) annotatable() Annotatable {
	return Annotatable{Kind: builtinmac.AnnWherePredicate, WherePredicate: x.n}
}
func (x stmtNode) annotatable() Annotatable { return builtinmac.StmtAnnotatable(x.n) }
func (x optExprNode) annotatable() Annotatable {
	return Annotatable{Kind: builtinmac.AnnExpr, Expr: x.n}
}

func (x itemNode) macCall() (*syntax.MacCall, bool, bool) {
	m, ok := x.n.Kind.(*syntax.MacCall)
	return m, false, ok
}
func (x assocNode) macCall() (*syntax.MacCall, bool, bool) {
	m, ok := x.n.Kind.(*syntax.MacCall)
	return m, false, ok
}
func (x foreignNode) macCall() (*syntax.MacCall, bool, bool) {
	m, ok := x.n.Kind.(*syntax.MacCall)
	return m, false, ok
}
func (variantNode) macCall() (*syntax.MacCall, bool, bool)      { return nil, false, false }
func (fieldDefNode) macCall() (*syntax.MacCall, bool, bool)     { return nil, false, false }
func (patFieldNode) macCall() (*syntax.MacCall, bool, bool)     { return nil, false, false }
func (exprFieldNode) macCall() (*syntax.MacCall, bool, bool)    { return nil, false, false }
func (paramNode) macCall() (*syntax.MacCall, bool, bool)        { return nil, false, false }
func (genericParamNode) macCall() (*syntax.MacCall, bool, bool) { return nil, false, false }
func (armNode) macCall() (*syntax.MacCall, bool, bool)          { return nil, false, false }
func (wherePredNode) macCall() (*syntax.MacCall, bool, bool)    { return nil, false, false }
func (x optExprNode) macCall() (*syntax.MacCall, bool, bool) {
	m, ok := x.n.Kind.(*syntax.MacCall)
	return m, false, ok
}

// macCall pulls macro invocations out of their statement kinds (rustc's
// `take_mac_call` for Stmt): they are statement macros, not items or
// expressions.
func (x stmtNode) macCall() (*syntax.MacCall, bool, bool) {
	switch k := x.n.Kind.(type) {
	case *syntax.MacCallStmt:
		return k.Mac, k.Style == syntax.MacStmtSemicolon, true
	case *syntax.StmtItem:
		if m, ok := k.Item.Kind.(*syntax.MacCall); ok {
			return m, m.Args.NeedSemicolon(), true
		}
	case *syntax.StmtSemi:
		if m, ok := k.Expr.Kind.(*syntax.MacCall); ok {
			return m, m.Args.NeedSemicolon(), true
		}
	}
	return nil, false, false
}

// placeholderVisibility is rustc's `InvocationKind::placeholder_visibility`:
// placeholders of unnamed fields keep the field's visibility, which
// resolve needs for tuple constructors before the field is expanded.
func placeholderVisibility(k *InvocationKind) *syntax.Visibility {
	if (k.Tag == InvocAttr || k.Tag == InvocDerive) && k.Item.Kind == builtinmac.AnnFieldDef && k.Item.FieldDef.Ident.Name == "" {
		v := k.Item.FieldDef.Vis
		return &v
	}
	return nil
}

// collect registers an invocation and returns its placeholder.
func (c *invocationCollector) collect(kind AstFragmentKind, ik InvocationKind) AstFragment {
	expn := base.FreshExpn()
	if ik.Tag == InvocGlobDelegation {
		c.cx.Resolver.RegisterGlobDelegation(expn)
	}
	vis := placeholderVisibility(&ik)
	data := c.cx.current
	data.ID = expn
	data.Depth++
	c.invocations = append(c.invocations, pendingInvoc{invoc: &Invocation{Kind: ik, FragmentKind: kind, ExpansionData: data}})
	return placeholder(kind, PlaceholderFromExpnId(expn), vis)
}

func (c *invocationCollector) collectBang(mac *syntax.MacCall, kind AstFragmentKind) AstFragment {
	return c.collect(kind, InvocationKind{Tag: InvocBang, Mac: mac, Span: mac.Span()})
}

func (c *invocationCollector) collectAttr(attr *syntax.Attribute, pos int, derives []syntax.Path, item Annotatable, kind AstFragmentKind) AstFragment {
	return c.collect(kind, InvocationKind{Tag: InvocAttr, Attr: attr, Pos: pos, Item: item, Derives: derives})
}

// takeFirstAttr removes the first attribute to process from *attrs (rustc's
// `take_first_attr`): the first `cfg`/`cfg_attr` if there is one, else the
// first attribute that may be a macro, together with the paths of the
// derives following it (needed to resolve legacy derive helpers).
func (c *invocationCollector) takeFirstAttr(attrs *[]*syntax.Attribute) (attr *syntax.Attribute, pos int, derives []syntax.Path, ok bool) {
	cfgPos, attrPos := -1, -1
	for i, a := range *attrs {
		if a.Kind != syntax.AttrNormal {
			continue
		}
		if _, marked := c.cx.expandedInertAttrs[a.ID]; marked {
			continue
		}
		name, hasName := a.Name()
		if hasName && (name == "cfg" || name == "cfg_attr") {
			cfgPos = i
			break
		}
		if attrPos < 0 && !(hasName && isBuiltinAttrName(name)) {
			attrPos = i
		}
	}
	switch {
	case cfgPos >= 0:
		pos = cfgPos
	case attrPos >= 0:
		pos = attrPos
	default:
		return nil, 0, nil, false
	}
	attr = (*attrs)[pos]
	rest := make([]*syntax.Attribute, 0, len(*attrs)-1)
	rest = append(append(rest, (*attrs)[:pos]...), (*attrs)[pos+1:]...)
	*attrs = rest
	if cfgPos < 0 {
		for _, a := range rest[pos:] {
			if a.Kind != syntax.AttrNormal || !a.HasName("derive") {
				continue
			}
			list, _ := a.MetaItemList()
			for i := range list {
				if mi := list[i].Item; mi != nil && mi.Kind.Kind == syntax.MetaWord {
					derives = append(derives, mi.Path)
				}
			}
		}
	}
	return attr, pos, derives, true
}

// insertAttrsAt inserts as at position pos of *attrs.
func insertAttrsAt(attrs *[]*syntax.Attribute, pos int, as ...*syntax.Attribute) {
	*attrs = slices.Insert(slices.Clip(*attrs), pos, as...)
}

// expandCfgTrue evaluates a `#[cfg]` taken from *attrs at pos; when it
// holds, a trace attribute takes its place (rustc's `expand_cfg_true`).
func (c *invocationCollector) expandCfgTrue(attrs *[]*syntax.Attribute, attr *syntax.Attribute, pos int) bool {
	ok, e, err := c.cx.strip.cfgTrue(attr)
	checkErr(err)
	if ok {
		insertAttrsAt(attrs, pos, toSynthetic(attr, syntax.SyntheticCfgTrace, e))
	}
	return ok
}

// expandCfgAttr replaces a `#[cfg_attr]` taken from *attrs at pos by its
// expansion (rustc's InvocationCollector::expand_cfg_attr).
func (c *invocationCollector) expandCfgAttr(attrs *[]*syntax.Attribute, attr *syntax.Attribute, pos int) {
	exp, err := c.cx.strip.expandCfgAttr(attr, false, nil)
	checkErr(err)
	insertAttrsAt(attrs, pos, exp...)
}

// flatMapPre is the attribute and macro part of rustc's `flat_map_node`.
// done reports that the node was removed (cfg) or replaced by a
// placeholder, frag holding its replacement; otherwise the caller walks
// the node and keeps it.
func (c *invocationCollector) flatMapPre(n collNode) (frag AstFragment, done bool) {
	for {
		attrs := n.attrs()
		attr, pos, derives, ok := c.takeFirstAttr(attrs)
		if ok {
			switch name, _ := attr.Name(); name {
			case "cfg":
				if c.expandCfgTrue(attrs, attr, pos) {
					continue
				}
				return AstFragment{Kind: n.fragKind()}, true
			case "cfg_attr":
				c.expandCfgAttr(attrs, attr, pos)
				continue
			}
			return c.collectAttr(attr, pos, derives, n.annotatable(), n.fragKind()), true
		}
		if mac, addSemi, ok := n.macCall(); ok {
			f := c.collectBang(mac, n.fragKind())
			if addSemi && len(f.Stmts) > 0 {
				f.Stmts[len(f.Stmts)-1] = addTrailingSemicolon(f.Stmts[len(f.Stmts)-1])
			}
			return f, true
		}
		return AstFragment{}, false
	}
}

// assignID gives a node its NodeId and makes it the lint node until the
// matching endID (rustc's `assign_id!` around the node's walk). It returns
// the previous lint node.
func (c *invocationCollector) assignID(id *syntax.NodeId) syntax.NodeId {
	old := c.cx.current.LintNodeId
	if c.monotonic {
		*id = c.cx.Resolver.NextNodeId()
		c.cx.current.LintNodeId = *id
	}
	return old
}

// endID restores the lint node saved by assignID.
func (c *invocationCollector) endID(old syntax.NodeId) { c.cx.current.LintNodeId = old }

// VisitId assigns NodeIds to the nodes assignID does not cover.
func (c *invocationCollector) VisitId(_ syntax.MutVisitor, id *syntax.NodeId) {
	if c.monotonic && *id == syntax.DummyNodeId {
		*id = c.cx.Resolver.NextNodeId()
	}
}

func (c *invocationCollector) FlatMapItem(v syntax.MutVisitor, it *syntax.Item, out []*syntax.Item) []*syntax.Item {
	for {
		if f, done := c.flatMapPre(itemNode{it}); done {
			return append(out, f.Items...)
		}
		if dm, ok := it.Kind.(*syntax.DelegationMac); ok {
			if dm.Glob {
				abort(errorf(it.Span, "glob delegation is only supported in impls"))
			}
			for _, d := range c.listDelegations(dm, it.Attrs, it.Vis, it.Span) {
				ni := &syntax.Item{Attrs: d.attrs, Span: d.span, Vis: d.vis, Kind: d.deleg}
				old := c.assignID(&ni.ID)
				syntax.MutWalkItem(v, ni)
				c.endID(old)
				out = append(out, ni)
			}
			return out
		}
		if m, ok := it.Kind.(*syntax.ItemMod); ok {
			if c.walkMod(v, it, m) {
				continue
			}
			return append(out, it)
		}
		old := c.assignID(&it.ID)
		syntax.MutWalkItem(v, it)
		c.endID(old)
		return append(out, it)
	}
}

// walkMod is the module case of rustc's `wrap_flat_map_node_walk_flat_map`
// for items: it loads an out-of-line module and walks the module with the
// module's path and directory. retry reports that loading added inner
// attributes, which must be processed first.
func (c *invocationCollector) walkMod(v syntax.MutVisitor, it *syntax.Item, m *syntax.ItemMod) (retry bool) {
	cx := c.cx
	cur := cx.current
	var filePath, dirPath string
	var own DirOwnership
	if m.Loaded {
		var err error
		dirPath, own, err = cx.modDirPath(m.Ident, it.Span, it.Attrs, cur.Module, cur.DirOwnership, m.Inline)
		checkErr(err)
		if !m.Inline {
			fp, ok, err := modFilePathFromAttr(it.Attrs, cur.Module.DirPath)
			checkErr(err)
			if ok {
				filePath = fp
			}
		}
	} else {
		oldLen := len(it.Attrs)
		pm, err := cx.parseExternalMod(m.Ident, it.Span, cur.Module, cur.DirOwnership, it.Attrs)
		checkErr(err)
		if len(pm.attrs) > 0 {
			it.Attrs = append(slices.Clip(it.Attrs), pm.attrs...)
		}
		m.Items, m.Spans, m.Loaded, m.Inline = pm.items, pm.spans, true, false
		if len(it.Attrs) > oldLen {
			return true
		}
		filePath, dirPath, own = pm.filePath, pm.dirPath, pm.dirOwnership
	}
	mod := cur.Module.WithDirPath(dirPath)
	mod.ModPath = append(slices.Clip(mod.ModPath), m.Ident)
	if filePath != "" {
		mod.FilePathStack = append(slices.Clip(mod.FilePathStack), filePath)
	}
	origMod, origOwn := cx.current.Module, cx.current.DirOwnership
	cx.current.Module, cx.current.DirOwnership = mod, own
	old := c.assignID(&it.ID)
	syntax.MutWalkItem(v, it)
	c.endID(old)
	cx.current.Module, cx.current.DirOwnership = origMod, origOwn
	return false
}

func (c *invocationCollector) FlatMapAssocItem(v syntax.MutVisitor, it *syntax.AssocItem, ctxt syntax.AssocCtxt, out []*syntax.AssocItem) []*syntax.AssocItem {
	if f, done := c.flatMapPre(assocNode{it, ctxt}); done {
		return append(out, f.AssocItems...)
	}
	if dm, ok := it.Kind.(*syntax.DelegationMac); ok {
		if dm.Glob {
			if ctxt == syntax.AssocTrait {
				abort(errorf(it.Span, "glob delegation is only supported in impls"))
			}
			if dm.QSelf != nil && dm.QSelf.Position == 0 {
				abort(errorf(it.Span, "qualified path without a trait in glob delegation"))
			}
			kind := fragKindOfAssocCtxt(ctxt)
			f := c.collect(kind, InvocationKind{Tag: InvocGlobDelegation, AssocItem: it, OfTrait: ctxt == syntax.AssocTraitImpl})
			return append(out, f.AssocItems...)
		}
		for _, d := range c.listDelegations(dm, it.Attrs, it.Vis, it.Span) {
			ni := &syntax.AssocItem{Attrs: d.attrs, Span: d.span, Vis: d.vis, Kind: d.deleg}
			old := c.assignID(&ni.ID)
			syntax.MutWalkAssocItem(v, ni, ctxt)
			c.endID(old)
			out = append(out, ni)
		}
		return out
	}
	old := c.assignID(&it.ID)
	syntax.MutWalkAssocItem(v, it, ctxt)
	c.endID(old)
	return append(out, it)
}

func (c *invocationCollector) FlatMapForeignItem(v syntax.MutVisitor, it *syntax.ForeignItem, out []*syntax.ForeignItem) []*syntax.ForeignItem {
	if f, done := c.flatMapPre(foreignNode{it}); done {
		return append(out, f.ForeignItems...)
	}
	old := c.assignID(&it.ID)
	syntax.MutWalkForeignItem(v, it)
	c.endID(old)
	return append(out, it)
}

func (c *invocationCollector) FlatMapVariant(v syntax.MutVisitor, x *syntax.Variant, out []*syntax.Variant) []*syntax.Variant {
	if f, done := c.flatMapPre(variantNode{x}); done {
		return append(out, f.Variants...)
	}
	old := c.assignID(&x.ID)
	syntax.MutWalkVariant(v, x)
	c.endID(old)
	return append(out, x)
}

func (c *invocationCollector) FlatMapWherePredicate(v syntax.MutVisitor, x *syntax.WherePredicate, out []*syntax.WherePredicate) []*syntax.WherePredicate {
	if f, done := c.flatMapPre(wherePredNode{x}); done {
		return append(out, f.WherePredicates...)
	}
	old := c.assignID(&x.ID)
	syntax.MutWalkWherePredicate(v, x)
	c.endID(old)
	return append(out, x)
}

func (c *invocationCollector) FlatMapFieldDef(v syntax.MutVisitor, x *syntax.FieldDef, out []*syntax.FieldDef) []*syntax.FieldDef {
	if f, done := c.flatMapPre(fieldDefNode{x}); done {
		return append(out, f.FieldDefs...)
	}
	old := c.assignID(&x.ID)
	syntax.MutWalkFieldDef(v, x)
	c.endID(old)
	return append(out, x)
}

func (c *invocationCollector) FlatMapPatField(v syntax.MutVisitor, x *syntax.PatField, out []*syntax.PatField) []*syntax.PatField {
	if f, done := c.flatMapPre(patFieldNode{x}); done {
		return append(out, f.PatFields...)
	}
	old := c.assignID(&x.ID)
	syntax.MutWalkPatField(v, x)
	c.endID(old)
	return append(out, x)
}

func (c *invocationCollector) FlatMapExprField(v syntax.MutVisitor, x *syntax.ExprField, out []*syntax.ExprField) []*syntax.ExprField {
	if f, done := c.flatMapPre(exprFieldNode{x}); done {
		return append(out, f.ExprFields...)
	}
	old := c.assignID(&x.ID)
	syntax.MutWalkExprField(v, x)
	c.endID(old)
	return append(out, x)
}

func (c *invocationCollector) FlatMapParam(v syntax.MutVisitor, x *syntax.Param, out []*syntax.Param) []*syntax.Param {
	if f, done := c.flatMapPre(paramNode{x}); done {
		return append(out, f.Params...)
	}
	old := c.assignID(&x.ID)
	syntax.MutWalkParam(v, x)
	c.endID(old)
	return append(out, x)
}

func (c *invocationCollector) FlatMapGenericParam(v syntax.MutVisitor, x *syntax.GenericParam, out []*syntax.GenericParam) []*syntax.GenericParam {
	if f, done := c.flatMapPre(genericParamNode{x}); done {
		return append(out, f.GenericParams...)
	}
	old := c.assignID(&x.ID)
	syntax.MutWalkGenericParam(v, x)
	c.endID(old)
	return append(out, x)
}

func (c *invocationCollector) FlatMapArm(v syntax.MutVisitor, x *syntax.Arm, out []*syntax.Arm) []*syntax.Arm {
	if f, done := c.flatMapPre(armNode{x}); done {
		return append(out, f.Arms...)
	}
	old := c.assignID(&x.ID)
	syntax.MutWalkArm(v, x)
	c.endID(old)
	return append(out, x)
}

func (c *invocationCollector) FlatMapStmt(v syntax.MutVisitor, s *syntax.Stmt, out []*syntax.Stmt) []*syntax.Stmt {
	// Invocations in semicolon-less expression statements are expanded as
	// expressions.
	if k, ok := s.Kind.(*syntax.StmtExpr); ok {
		if _, isMac := k.Expr.Kind.(*syntax.MacCall); isMac {
			c.cx.current.IsTrailingMac = true
			out = syntax.MutWalkFlatMapStmt(v, s, out)
			c.cx.current.IsTrailingMac = false
			return out
		}
		return syntax.MutWalkFlatMapStmt(v, s, out)
	}
	if f, done := c.flatMapPre(stmtNode{s}); done {
		return append(out, f.Stmts...)
	}
	if si, ok := s.Kind.(*syntax.StmtItem); ok {
		if dm, ok := si.Item.Kind.(*syntax.DelegationMac); ok {
			if dm.Glob {
				abort(errorf(si.Item.Span, "glob delegation is only supported in impls"))
			}
			for _, d := range c.listDelegations(dm, si.Item.Attrs, si.Item.Vis, si.Item.Span) {
				ni := &syntax.Item{Attrs: d.attrs, Span: d.span, Vis: d.vis, Kind: d.deleg}
				ns := &syntax.Stmt{Span: ni.Span, Kind: &syntax.StmtItem{Item: ni}}
				old := c.assignID(&ns.ID)
				out = syntax.MutWalkFlatMapStmt(v, ns, out)
				c.endID(old)
			}
			return out
		}
	}
	old := c.assignID(&s.ID)
	out = syntax.MutWalkFlatMapStmt(v, s, out)
	c.endID(old)
	return out
}

func (c *invocationCollector) FilterMapExpr(v syntax.MutVisitor, e *syntax.Expr) *syntax.Expr {
	if f, done := c.flatMapPre(optExprNode{e}); done {
		return f.Expr
	}
	old := c.assignID(&e.ID)
	syntax.MutWalkExpr(v, e)
	c.endID(old)
	return e
}

// visitExprNode is rustc's `visit_node` for expressions (kind Expr or
// MethodReceiverExpr): the expression is replaced in place.
func (c *invocationCollector) visitExprNode(v syntax.MutVisitor, e *syntax.Expr, kind AstFragmentKind) {
	for {
		attr, pos, derives, ok := c.takeFirstAttr(&e.Attrs)
		if ok {
			switch name, _ := attr.Name(); name {
			case "cfg":
				abort(errorf(attr.Span, "removing an expression is not supported in this position"))
			case "cfg_attr":
				c.expandCfgAttr(&e.Attrs, attr, pos)
				continue
			}
			orig := new(syntax.Expr)
			*orig = *e
			f := c.collectAttr(attr, pos, derives, Annotatable{Kind: builtinmac.AnnExpr, Expr: orig}, kind)
			*e = *f.Expr
			return
		}
		if mac, ok := e.Kind.(*syntax.MacCall); ok {
			*e = *c.collectBang(mac, kind).Expr
			return
		}
		old := c.assignID(&e.ID)
		syntax.MutWalkExpr(v, e)
		c.endID(old)
		return
	}
}

func (c *invocationCollector) VisitExpr(v syntax.MutVisitor, e *syntax.Expr) {
	c.visitExprNode(v, e, builtinmac.FragExpr)
}

func (c *invocationCollector) VisitMethodReceiverExpr(v syntax.MutVisitor, e *syntax.Expr) {
	c.visitExprNode(v, e, builtinmac.FragMethodReceiverExpr)
}

func (c *invocationCollector) VisitTy(v syntax.MutVisitor, t *syntax.Ty) {
	if mac, ok := t.Kind.(*syntax.MacCall); ok {
		*t = *c.collectBang(mac, builtinmac.FragTy).Ty
		return
	}
	old := c.assignID(&t.ID)
	// The pre-expansion name of an `impl Trait` names its opaque type.
	if _, ok := t.Kind.(*syntax.TyImplTrait); ok && c.monotonic {
		name := strings.ReplaceAll(syntax.TyToString(t, c.cx.editionOf), "\n", " ")
		c.cx.Resolver.InsertImplTraitName(t.ID, name)
	}
	syntax.MutWalkTy(v, t)
	c.endID(old)
}

func (c *invocationCollector) VisitPat(v syntax.MutVisitor, p *syntax.Pat) {
	if mac, ok := p.Kind.(*syntax.MacCall); ok {
		*p = *c.collectBang(mac, builtinmac.FragPat).Pat
		return
	}
	old := c.assignID(&p.ID)
	syntax.MutWalkPat(v, p)
	c.endID(old)
}

func (c *invocationCollector) VisitCrate(v syntax.MutVisitor, k *syntax.Crate) {
	for {
		attr, pos, derives, ok := c.takeFirstAttr(&k.Attrs)
		if ok {
			switch name, _ := attr.Name(); name {
			case "cfg":
				if !c.expandCfgTrue(&k.Attrs, attr, pos) {
					// Attributes above a false `#![cfg]` stay: they may
					// configure crate properties. The standard library
					// imports stay too.
					k.Attrs = k.Attrs[:pos:pos]
					if n := c.cx.NumStandardLibraryImports; len(k.Items) > n {
						k.Items = k.Items[:n:n]
					}
				}
				continue
			case "cfg_attr":
				c.expandCfgAttr(&k.Attrs, attr, pos)
				continue
			}
			orig := new(syntax.Crate)
			*orig = *k
			f := c.collectAttr(attr, pos, derives, Annotatable{Kind: builtinmac.AnnCrate, Crate: orig}, builtinmac.FragCrate)
			*k = *f.Crate
			return
		}
		old := c.assignID(&k.ID)
		syntax.MutWalkCrate(v, k)
		c.endID(old)
		return
	}
}

func (c *invocationCollector) VisitBlock(v syntax.MutVisitor, b *syntax.Block) {
	orig := c.cx.current.DirOwnership
	c.cx.current.DirOwnership = DirOwnership{Kind: DirUnownedViaBlock}
	syntax.MutWalkBlock(v, b)
	c.cx.current.DirOwnership = orig
}

// delegItem is one delegation item built from a delegation macro.
type delegItem struct {
	attrs []*syntax.Attribute
	span  base.Span
	vis   syntax.Visibility
	deleg *syntax.Delegation
}

// listDelegations expands a list delegation `reuse prefix::{a, b}` into
// single delegations.
func (c *invocationCollector) listDelegations(dm *syntax.DelegationMac, attrs []*syntax.Attribute, vis syntax.Visibility, span base.Span) []delegItem {
	if len(dm.Suffixes) == 0 {
		abort(errorf(span, "empty list delegation is not supported"))
	}
	return buildSingleDelegations(dm, attrs, vis, dm.Suffixes, span,
		syntax.DelegationSource{Kind: syntax.DelegationList, Expn: base.FreshExpn()})
}

// buildSingleDelegations is rustc's `build_single_delegations`.
func buildSingleDelegations(dm *syntax.DelegationMac, attrs []*syntax.Attribute, vis syntax.Visibility, suffixes []syntax.DelegationSuffix, itemSpan base.Span, source syntax.DelegationSource) []delegItem {
	fromGlob := source.Kind == syntax.DelegationGlob
	out := make([]delegItem, 0, len(suffixes))
	for _, s := range suffixes {
		path := builtinmac.ClonePath(&dm.Prefix)
		path.Segments = append(slices.Clip(path.Segments), syntax.PathSegment{Ident: s.Ident})
		var qself *syntax.QSelf
		if dm.QSelf != nil {
			qself = &syntax.QSelf{Ty: builtinmac.CloneTy(dm.QSelf.Ty), PathSpan: dm.QSelf.PathSpan, Position: dm.QSelf.Position}
		}
		var body *syntax.Block
		if dm.Body != nil {
			body = builtinmac.CloneBlock(dm.Body)
		}
		ident := s.Ident
		if s.Rename.Name != "" {
			ident = s.Rename
		}
		sp := s.Ident.Span
		if fromGlob {
			sp = itemSpan
		}
		v := vis
		if v.Path != nil {
			p := builtinmac.ClonePath(v.Path)
			v.Path = &p
			v.ID = syntax.DummyNodeId
		}
		out = append(out, delegItem{attrs: builtinmac.CloneAttrs(attrs), span: sp, vis: v,
			deleg: &syntax.Delegation{QSelf: qself, Path: path, Ident: ident, Rename: s.Rename, Body: body, Source: source}})
	}
	return out
}
