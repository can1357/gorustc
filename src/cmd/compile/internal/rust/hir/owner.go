package hir

import (
	"cmp"
	"iter"
	"slices"
	"sync"

	"cmd/compile/internal/rust/base"
)

// ParentedNode is a node with the local id of its parent in the same
// owner (the input of [NewOwnerNodes]). The owner node's parent is
// InvalidLocalId.
type ParentedNode struct {
	Parent ItemLocalId
	Node   Node
}

// OwnerNodes is the complete HIR of one owner: every node indexed by its
// ItemLocalId with parent links, and the owner's bodies. It is built by
// [NewOwnerInfo] (or decoded) and immutable afterwards.
type OwnerNodes struct {
	Owner base.DefId
	// nodes and parents are indexed by ItemLocalId: the node and the
	// local id of its parent; nodes[0] is the owner node, whose parent is
	// InvalidLocalId.
	nodes   []Node
	parents []ItemLocalId
	// bodies are the owner's bodies sorted by the local id of their value
	// expression (the BodyId).
	bodies []*Body
	// localDefs are the definitions whose HIR node lives in this owner
	// (the owner itself, generic params, closures, anon consts, inline
	// consts, fields, variants, constructors, opaque types), sorted by
	// DefId.
	localDefs []localDef
}

type localDef struct {
	def   base.DefId
	local ItemLocalId
}

func cmpDefId(a, b base.DefId) int {
	if c := cmp.Compare(a.Krate, b.Krate); c != 0 {
		return c
	}
	return cmp.Compare(a.Index, b.Index)
}

// OwnerNode returns the owner's root node.
func (o *OwnerNodes) OwnerNode() OwnerNode {
	return o.nodes[0].(OwnerNode)
}

// NumNodes returns the number of local ids of the owner (the owner node
// included).
func (o *OwnerNodes) NumNodes() int { return len(o.nodes) }

// NodeAt returns the node with local id l.
func (o *OwnerNodes) NodeAt(l ItemLocalId) Node { return o.nodes[l] }

// ParentAt returns the local id of the parent of node l (InvalidLocalId
// for the owner node).
func (o *OwnerNodes) ParentAt(l ItemLocalId) ItemLocalId { return o.parents[l] }

// HirId returns the HirId of a local id of this owner.
func (o *OwnerNodes) HirId(local ItemLocalId) HirId { return HirId{Owner: o.Owner, Local: local} }

// Node returns the node with the given HirId, which must belong to o.
func (o *OwnerNodes) Node(id HirId) Node {
	if id.Owner != o.Owner {
		base.Bugf("HirId %v is not in owner %v", id, o.Owner)
	}
	return o.nodes[id.Local]
}

// Parent returns the parent of a non-owner node.
func (o *OwnerNodes) Parent(id HirId) HirId {
	if id.Owner != o.Owner || id.Local == 0 {
		base.Bugf("Parent(%v) not within owner %v", id, o.Owner)
	}
	return o.HirId(o.parents[id.Local])
}

// ParentIter yields the ancestors of id inside the owner, nearest first,
// ending with the owner node (rustc's parent_iter restricted to one owner).
func (o *OwnerNodes) ParentIter(id HirId) iter.Seq2[HirId, Node] {
	return func(yield func(HirId, Node) bool) {
		if id.Owner != o.Owner {
			base.Bugf("ParentIter(%v) not within owner %v", id, o.Owner)
		}
		for l := id.Local; l != 0; {
			l = o.parents[l]
			if !yield(o.HirId(l), o.nodes[l]) {
				return
			}
		}
	}
}

// All yields every node of the owner in local id order.
func (o *OwnerNodes) All() iter.Seq2[HirId, Node] {
	return func(yield func(HirId, Node) bool) {
		for i, n := range o.nodes {
			if !yield(o.HirId(ItemLocalId(i)), n) {
				return
			}
		}
	}
}

// Body returns a body of this owner; it implements [BodyMap].
func (o *OwnerNodes) Body(id BodyId) *Body {
	if id.HirId.Owner != o.Owner {
		base.Bugf("body %v is not in owner %v", id.HirId, o.Owner)
	}
	b := o.body(id.HirId.Local)
	if b == nil {
		base.Bugf("no body %v in owner %v", id.HirId, o.Owner)
	}
	return b
}

func (o *OwnerNodes) body(l ItemLocalId) *Body { return findBody(o.bodies, l) }

func findBody(bodies []*Body, l ItemLocalId) *Body {
	i, ok := slices.BinarySearchFunc(bodies, l, func(b *Body, l ItemLocalId) int { return cmp.Compare(b.Value.HirId.Local, l) })
	if !ok {
		return nil
	}
	return bodies[i]
}

// BodyIds returns the owner's bodies in local id order.
func (o *OwnerNodes) BodyIds() []BodyId {
	ids := make([]BodyId, len(o.bodies))
	for i, b := range o.bodies {
		ids[i] = BodyId{HirId: b.Value.HirId}
	}
	return ids
}

// NumBodies returns the number of bodies of the owner.
func (o *OwnerNodes) NumBodies() int { return len(o.bodies) }

// BodyOwner returns the node owning a body: the item, closure expression,
// anon const or inline const (rustc's hir_body_owner).
func (o *OwnerNodes) BodyOwner(id BodyId) HirId { return o.Parent(id.HirId) }

// LocalDefHirId returns the HirId of a definition whose node is in this
// owner.
func (o *OwnerNodes) LocalDefHirId(def base.DefId) (HirId, bool) {
	i, ok := slices.BinarySearchFunc(o.localDefs, def, func(d localDef, def base.DefId) int { return cmpDefId(d.def, def) })
	if !ok {
		return HirId{Owner: o.Owner}, false
	}
	return o.HirId(o.localDefs[i].local), true
}

// OwnerInfo is everything AST lowering produces for one owner; it is
// self-contained so that owners can be lowered lazily, one query per owner.
type OwnerInfo struct {
	Nodes *OwnerNodes
	// Attrs are the attributes of the owner's nodes.
	Attrs AttributeMap
	// parenting gives each owner nested in this one (items in blocks,
	// trait and impl items, foreign items, nested items of a module) the
	// local id of the node it is nested in, sorted by DefId. Owners nested
	// directly in the owner node are absent.
	parenting []localDef
	// traits are the traits in scope at method calls and type-relative
	// paths, by increasing local id of the expression or path node.
	traits []TraitMapEntry
}

// OwnerNode returns the owner's root node.
func (i *OwnerInfo) OwnerNode() OwnerNode { return i.Nodes.OwnerNode() }

// NewSyntheticOwner returns the OwnerNodes of a definition with no source
// (rustc's OwnerNodes::synthetic).
func NewSyntheticOwner(def base.DefId) *OwnerNodes {
	return &OwnerNodes{
		Owner:     def,
		nodes:     []Node{&Synthetic{OwnerId: def}},
		parents:   []ItemLocalId{InvalidLocalId},
		localDefs: []localDef{{def: def}},
	}
}

// indexOwner builds the node table of an owner by walking its tree and its
// bodies (rustc_ast_lowering's index_hir). bodies must be sorted by local
// id; numNodes is the number of local ids the lowering allocated
// (including 0 for the owner). It returns the nodes and the parenting of
// nested owners (sorted). Every local id in 1..numNodes-1 must be reached
// exactly once, and every id must belong to the owner; violations panic
// with base.Bugf.
func indexOwner(owner OwnerNode, bodies []*Body, numNodes int) (*OwnerNodes, []localDef) {
	def := OwnerDefId(owner)
	if numNodes < 1 {
		base.Bugf("indexOwner(%v): numNodes %d < 1", def, numNodes)
	}
	c := collectors.Get().(*nodeCollector)
	c.owner, c.bodies = def, bodies
	c.nodes, c.parents = make([]Node, numNodes), make([]ItemLocalId, numNodes)
	c.localDefs = []localDef{{def: def}}
	switch o := owner.(type) {
	case *Crate:
		c.VisitMod(o.Mod, o.Mod.Spans.InnerSpan, MakeOwnerHirId(def))
	case *Item:
		c.VisitItem(o)
	case *TraitItem:
		c.VisitTraitItem(o)
	case *ImplItem:
		c.VisitImplItem(o)
	case *ForeignItem:
		c.VisitForeignItem(o)
	case *Synthetic:
		base.Bugf("indexOwner on a synthetic owner")
	}
	c.nodes[0], c.parents[0] = owner, InvalidLocalId
	for i, n := range c.nodes {
		if n == nil {
			base.Bugf("ID %v not encountered when visiting item HIR", HirId{Owner: def, Local: ItemLocalId(i)})
		}
	}
	if len(bodies) == 0 {
		bodies = nil // one representation of "no bodies"
	}
	sortLocalDefs(c.localDefs, "has two HIR nodes")
	sortLocalDefs(c.parenting, "is nested twice")
	o, parenting := &OwnerNodes{Owner: def, nodes: c.nodes, parents: c.parents, bodies: bodies, localDefs: c.localDefs}, c.parenting
	*c = nodeCollector{}
	c.Self = c
	collectors.Put(c)
	return o, parenting
}

// collectors pools indexOwner's walkers (a walker that panicked is not
// returned).
var collectors = sync.Pool{New: func() any {
	c := &nodeCollector{}
	c.Self = c
	return c
}}

// sortLocalDefs sorts s by DefId (cheap: walks mostly meet definitions in
// DefIndex order) and rejects duplicates.
func sortLocalDefs(s []localDef, what string) {
	byDef := func(a, b localDef) int { return cmpDefId(a.def, b.def) }
	if !slices.IsSortedFunc(s, byDef) {
		slices.SortFunc(s, byDef)
	}
	for i := 1; i < len(s); i++ {
		if s[i].def == s[i-1].def {
			base.Bugf("DefId %v %s: %d and %d", s[i].def, what, s[i-1].local, s[i].local)
		}
	}
}

// nodeCollector is rustc_ast_lowering's NodeCollector.
type nodeCollector struct {
	VisitorBase
	owner      base.DefId
	bodies     []*Body
	nodes      []Node
	parents    []ItemLocalId
	parenting  []localDef
	localDefs  []localDef
	parentNode ItemLocalId
}

func (c *nodeCollector) insert(id HirId, n Node) {
	if id.Owner != c.owner {
		base.Bugf("inconsistent HirId %v for %T in owner %v", id, n, c.owner)
	}
	if id.Local == 0 || id.Local == InvalidLocalId {
		base.Bugf("invalid local id in %v for %T", id, n)
	}
	if id.Local == c.parentNode {
		base.Bugf("node %v (%T) is its own parent", id, n)
	}
	if int(id.Local) >= len(c.nodes) {
		base.Bugf("HirId %v (%T) beyond the owner's %d allocated ids", id, n, len(c.nodes))
	}
	if prev := c.nodes[id.Local]; prev != nil {
		// A use path's segments are walked once per namespace resolution
		// (as in rustc); anything else seen twice is a lowering bug.
		if prev == n && c.parents[id.Local] == c.parentNode {
			return
		}
		base.Bugf("HirId %v assigned twice: %T and %T", id, prev, n)
	}
	c.nodes[id.Local], c.parents[id.Local] = n, c.parentNode
}

func (c *nodeCollector) def(def base.DefId, id HirId) {
	c.localDefs = append(c.localDefs, localDef{def: def, local: id.Local})
}

func (c *nodeCollector) withParent(id HirId, f func()) {
	saved := c.parentNode
	c.parentNode = id.Local
	f()
	c.parentNode = saved
}

func (c *nodeCollector) insertNested(def base.DefId) {
	if c.parentNode != 0 {
		c.parenting = append(c.parenting, localDef{def: def, local: c.parentNode})
	}
}

func (c *nodeCollector) VisitNestedItem(id ItemId)               { c.insertNested(id.OwnerId) }
func (c *nodeCollector) VisitNestedTraitItem(id TraitItemId)     { c.insertNested(id.OwnerId) }
func (c *nodeCollector) VisitNestedImplItem(id ImplItemId)       { c.insertNested(id.OwnerId) }
func (c *nodeCollector) VisitNestedForeignItem(id ForeignItemId) { c.insertNested(id.OwnerId) }

func (c *nodeCollector) VisitNestedBody(id BodyId) {
	if id.HirId.Owner != c.owner {
		base.Bugf("body %v visited from owner %v", id.HirId, c.owner)
	}
	b := findBody(c.bodies, id.HirId.Local)
	if b == nil {
		base.Bugf("missing body %v", id.HirId)
	}
	c.VisitBody(b)
}

func (c *nodeCollector) VisitUse(tree *UseTree, id HirId, _ base.DefId) {
	if !id.IsOwner() {
		c.insert(id, tree)
	}
	WalkUse(c, tree, id)
}

func (c *nodeCollector) VisitParam(p *Param) {
	c.insert(p.HirId, p)
	c.withParent(p.HirId, func() { WalkParam(c, p) })
}

func (c *nodeCollector) VisitItem(i *Item) {
	if i.OwnerId != c.owner {
		base.Bugf("VisitItem of %v inside owner %v", i.OwnerId, c.owner)
	}
	c.withParent(i.HirId(), func() {
		if s, ok := i.Kind.(*ItemStruct); ok {
			if id, ok := s.Data.CtorHirId(); ok {
				c.insert(id, s.Data)
				c.def(s.Data.CtorDef, id)
			}
		}
		WalkItem(c, i)
	})
}

func (c *nodeCollector) VisitForeignItem(fi *ForeignItem) {
	c.withParent(fi.HirId(), func() { WalkForeignItem(c, fi) })
}

func (c *nodeCollector) VisitGenericParam(p *GenericParam) {
	c.insert(p.HirId, p)
	c.def(p.DefId, p.HirId)
	WalkGenericParam(c, p)
}

func (c *nodeCollector) VisitConstParamDefault(param HirId, ct *ConstArg) {
	c.withParent(param, func() { WalkConstParamDefault(c, ct) })
}

func (c *nodeCollector) VisitTraitItem(ti *TraitItem) {
	c.withParent(ti.HirId(), func() { WalkTraitItem(c, ti) })
}

func (c *nodeCollector) VisitImplItem(ii *ImplItem) {
	c.withParent(ii.HirId(), func() { WalkImplItem(c, ii) })
}

func (c *nodeCollector) VisitPat(p *Pat) {
	c.insert(p.HirId, p)
	c.withParent(p.HirId, func() { WalkPat(c, p) })
}

func (c *nodeCollector) VisitPatExpr(e *PatExpr) {
	c.insert(e.HirId, e)
	c.withParent(e.HirId, func() { WalkPatExpr(c, e) })
}

func (c *nodeCollector) VisitPatField(f *PatField) {
	c.insert(f.HirId, f)
	c.withParent(f.HirId, func() { WalkPatField(c, f) })
}

func (c *nodeCollector) VisitArm(a *Arm) {
	c.insert(a.HirId, a)
	c.withParent(a.HirId, func() { WalkArm(c, a) })
}

func (c *nodeCollector) VisitOpaqueTy(o *OpaqueTy) {
	c.insert(o.HirId, o)
	c.def(o.DefId, o.HirId)
	c.withParent(o.HirId, func() { WalkOpaqueTy(c, o) })
}

func (c *nodeCollector) VisitAnonConst(a *AnonConst) {
	c.insert(a.HirId, a)
	c.def(a.DefId, a.HirId)
	c.withParent(a.HirId, func() { WalkAnonConst(c, a) })
}

func (c *nodeCollector) VisitInlineConst(b *ConstBlock) {
	c.insert(b.HirId, b)
	c.def(b.DefId, b.HirId)
	c.withParent(b.HirId, func() { WalkInlineConst(c, b) })
}

func (c *nodeCollector) VisitExpr(e *Expr) {
	c.insert(e.HirId, e)
	if cl, ok := e.Kind.(*Closure); ok {
		c.def(cl.DefId, e.HirId)
	}
	c.withParent(e.HirId, func() { WalkExpr(c, e) })
}

func (c *nodeCollector) VisitExprField(f *ExprField) {
	c.insert(f.HirId, f)
	c.withParent(f.HirId, func() { WalkExprField(c, f) })
}

func (c *nodeCollector) VisitConstArgExprField(f *ConstArgExprField) {
	c.insert(f.HirId, f)
	c.withParent(f.HirId, func() { WalkConstArgExprField(c, f) })
}

func (c *nodeCollector) VisitStmt(s *Stmt) {
	c.insert(s.HirId, s)
	c.withParent(s.HirId, func() { WalkStmt(c, s) })
}

func (c *nodeCollector) VisitPathSegment(s *PathSegment) {
	// As in rustc, children of a segment get the segment's parent.
	c.insert(s.HirId, s)
	WalkPathSegment(c, s)
}

func (c *nodeCollector) VisitTy(t *Ty) {
	c.insert(t.HirId, t)
	c.withParent(t.HirId, func() { WalkTy(c, t) })
}

func (c *nodeCollector) VisitConstArg(ct *ConstArg) {
	c.insert(ct.HirId, ct)
	c.withParent(ct.HirId, func() { WalkConstArg(c, ct) })
}

func (c *nodeCollector) VisitInfer(id HirId, _ base.Span, kind InferKind) {
	switch {
	case kind.Ty != nil:
		c.insert(id, kind.Ty)
	case kind.Const != nil:
		c.insert(id, kind.Const)
	default:
		c.insert(id, kind.Ambig)
	}
}

func (c *nodeCollector) VisitTraitRef(t *TraitRef) {
	c.insert(t.HirRefId, t)
	c.withParent(t.HirRefId, func() { WalkTraitRef(c, t) })
}

func (c *nodeCollector) VisitBlock(b *Block) {
	c.insert(b.HirId, b)
	c.withParent(b.HirId, func() { WalkBlock(c, b) })
}

func (c *nodeCollector) VisitLocal(l *LetStmt) {
	c.insert(l.HirId, l)
	c.withParent(l.HirId, func() { WalkLocal(c, l) })
}

func (c *nodeCollector) VisitVariant(v *Variant) {
	c.insert(v.HirId, v)
	c.def(v.DefId, v.HirId)
	c.withParent(v.HirId, func() {
		if id, ok := v.Data.CtorHirId(); ok {
			c.insert(id, v.Data)
			c.def(v.Data.CtorDef, id)
		}
		WalkVariant(c, v)
	})
}

func (c *nodeCollector) VisitFieldDef(f *FieldDef) {
	c.insert(f.HirId, f)
	c.def(f.DefId, f.HirId)
	c.withParent(f.HirId, func() { WalkFieldDef(c, f) })
}

func (c *nodeCollector) VisitAssocItemConstraint(ac *AssocItemConstraint) {
	c.insert(ac.HirId, ac)
	c.withParent(ac.HirId, func() { WalkAssocItemConstraint(c, ac) })
}

func (c *nodeCollector) VisitWherePredicate(p *WherePredicate) {
	c.insert(p.HirId, p)
	c.withParent(p.HirId, func() { WalkWherePredicate(c, p) })
}

func (c *nodeCollector) VisitPatternTypePattern(p *TyPat) {
	c.insert(p.HirId, p)
	c.withParent(p.HirId, func() { WalkTyPat(c, p) })
}

// TraitMapEntry is the trait-map entry of one node: the traits in scope at
// a method call or type-relative path.
type TraitMapEntry struct {
	Local  ItemLocalId
	Traits []TraitCandidate
}

// NewOwnerInfo builds an owner from what lowering produces: the owner
// node, the number of local ids allocated (including 0 for the owner), the
// bodies (in any order), the attributes and the trait map (in increasing
// local id order). It takes ownership of bodies and traits, and indexes
// the owner: every local id in 1..numNodes-1 must be reached exactly once
// by the walk of the owner and its bodies, every id must belong to the
// owner, and each definition may have one node; violations panic with
// base.Bugf.
func NewOwnerInfo(node OwnerNode, numNodes int, bodies []*Body, attrs AttributeMap, traits []TraitMapEntry) *OwnerInfo {
	byLocal := func(a, b *Body) int { return cmp.Compare(a.Value.HirId.Local, b.Value.HirId.Local) }
	if !slices.IsSortedFunc(bodies, byLocal) {
		slices.SortFunc(bodies, byLocal)
	}
	for i := 1; i < len(traits); i++ {
		if traits[i].Local <= traits[i-1].Local {
			base.Bugf("NewOwnerInfo(%v): trait map not in increasing local id order", OwnerDefId(node))
		}
	}
	nodes, parenting := indexOwner(node, bodies, numNodes)
	return &OwnerInfo{Nodes: nodes, Attrs: attrs, parenting: parenting, traits: traits}
}

// ParentOf returns the local id of the node an owner nested in this one
// is nested in; false for owners nested directly in the owner node (and
// for owners that are not nested in this one).
func (i *OwnerInfo) ParentOf(owner base.DefId) (ItemLocalId, bool) {
	j, ok := slices.BinarySearchFunc(i.parenting, owner, func(d localDef, def base.DefId) int { return cmpDefId(d.def, def) })
	if !ok {
		return 0, false
	}
	return i.parenting[j].local, true
}

// TraitsAt returns the traits in scope at node l (nil if none recorded).
func (i *OwnerInfo) TraitsAt(l ItemLocalId) []TraitCandidate {
	j, ok := slices.BinarySearchFunc(i.traits, l, func(t TraitMapEntry, l ItemLocalId) int { return cmp.Compare(t.Local, l) })
	if !ok {
		return nil
	}
	return i.traits[j].Traits
}

// NumLocalDefs returns the number of definitions whose HIR node is in this
// owner (the owner's own DefId included).
func (o *OwnerNodes) NumLocalDefs() int { return len(o.localDefs) }

// NewOwnerNodes returns an owner's node table built by the caller instead
// of by walking the owner (for harnesses that assemble HIR by hand):
// nodes indexed by local id, the bodies in any order and the local id of
// every definition whose node is in the owner. It takes ownership of
// bodies.
func NewOwnerNodes(owner base.DefId, nodes []ParentedNode, bodies []*Body, localDefs map[base.DefId]ItemLocalId) *OwnerNodes {
	slices.SortFunc(bodies, func(a, b *Body) int { return cmp.Compare(a.Value.HirId.Local, b.Value.HirId.Local) })
	if len(bodies) == 0 {
		bodies = nil
	}
	defs := make([]localDef, 0, len(localDefs))
	for d, l := range localDefs {
		defs = append(defs, localDef{def: d, local: l})
	}
	sortLocalDefs(defs, "has two HIR nodes")
	o := &OwnerNodes{Owner: owner, nodes: make([]Node, len(nodes)), parents: make([]ItemLocalId, len(nodes)), bodies: bodies, localDefs: defs}
	for i, n := range nodes {
		o.nodes[i], o.parents[i] = n.Node, n.Parent
	}
	return o
}
