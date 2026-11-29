package hir

import (
	"fmt"
	"strconv"
	"strings"

	"cmd/compile/internal/rust/base"
)

// This file is the HIR debug printer: a compact, deterministic
// S-expression rendering of owners, bodies, types and patterns. Lists that
// fit in the line width are printed on one line; longer lists put each
// child on its own indented line.
//
// Conventions: a node's head carries `#N` (its ItemLocalId) when
// PrintOptions.Ids is set; DefIds print as `krate:index`; resolutions print
// as Res.String(); nested bodies are printed inline where they are
// referenced when the printer has the owner's bodies, else as `body#N`.

// PrintOptions configure the debug printer.
type PrintOptions struct {
	// Ids prints the local id of every node after its head.
	Ids bool
	// Width is the line width; 0 means 100.
	Width int
	// Bodies resolves nested bodies for inline printing; nil prints
	// references.
	Bodies BodyMap
}

// PrintOwner renders an owner and its bodies, with ids.
func PrintOwner(o *OwnerNodes) string {
	return PrintOwnerWith(o, PrintOptions{Ids: true})
}

// PrintOwnerWith renders an owner with the given options; Bodies defaults
// to the owner's bodies.
func PrintOwnerWith(o *OwnerNodes, opts PrintOptions) string {
	if opts.Bodies == nil {
		opts.Bodies = o
	}
	p := newPrinter(opts)
	return p.render(p.ownerNode(o.OwnerNode()))
}

// PrintBody renders a body without ids.
func PrintBody(b *Body) string {
	return printWith(PrintOptions{}, func(p *printer) sexp { return p.body(b) })
}

// PrintExpr renders an expression without ids.
func PrintExpr(e *Expr) string {
	return printWith(PrintOptions{}, func(p *printer) sexp { return p.expr(e) })
}

// PrintTy renders a type without ids.
func PrintTy(t *Ty) string {
	return printWith(PrintOptions{}, func(p *printer) sexp { return p.ty(t) })
}

// PrintPat renders a pattern without ids.
func PrintPat(pt *Pat) string {
	return printWith(PrintOptions{}, func(p *printer) sexp { return p.pat(pt) })
}

// PrintNode renders any node with the given options.
func PrintNode(n Node, opts PrintOptions) string {
	return printWith(opts, func(p *printer) sexp { return p.node(n) })
}

func printWith(opts PrintOptions, f func(*printer) sexp) string {
	p := newPrinter(opts)
	return p.render(f(p))
}

// sexp is an atom (list == nil and !isList) or a list; width is the
// length of its single-line rendering.
type sexp struct {
	atom   string
	list   []sexp
	isList bool
	width  int
}

func atom(s string) sexp { return sexp{atom: s, width: len(s)} }

func list(xs ...sexp) sexp {
	w := 1
	for i, x := range xs {
		if i > 0 {
			w++
		}
		w += x.width
	}
	return sexp{list: xs, isList: true, width: w + 1}
}

type printer struct {
	opts PrintOptions
	sb   strings.Builder
}

func newPrinter(opts PrintOptions) *printer {
	if opts.Width == 0 {
		opts.Width = 100
	}
	return &printer{opts: opts}
}

func (p *printer) render(s sexp) string {
	p.sb.Reset()
	p.write(s, 0)
	return p.sb.String()
}

func (p *printer) writeFlat(s sexp) {
	if !s.isList {
		p.sb.WriteString(s.atom)
		return
	}
	p.sb.WriteByte('(')
	for i, x := range s.list {
		if i > 0 {
			p.sb.WriteByte(' ')
		}
		p.writeFlat(x)
	}
	p.sb.WriteByte(')')
}

func (p *printer) write(s sexp, indent int) {
	if !s.isList || indent+s.width <= p.opts.Width {
		p.writeFlat(s)
		return
	}
	p.sb.WriteByte('(')
	i := 0
	for ; i < len(s.list) && !s.list[i].isList; i++ {
		if i > 0 {
			p.sb.WriteByte(' ')
		}
		p.sb.WriteString(s.list[i].atom)
	}
	for ; i < len(s.list); i++ {
		p.sb.WriteByte('\n')
		p.sb.WriteString(strings.Repeat("  ", indent/2+1))
		p.write(s.list[i], indent+2)
	}
	p.sb.WriteByte(')')
}

// head returns the head atom of a node, with its local id if requested.
func (p *printer) head(name string, id HirId) sexp {
	if p.opts.Ids {
		return atom(name + "#" + strconv.Itoa(int(id.Local)))
	}
	return atom(name)
}

func node(h sexp, rest ...sexp) sexp { return list(append([]sexp{h}, rest...)...) }

func defAtom(d base.DefId) sexp {
	if !d.IsValid() {
		return atom("?")
	}
	return atom(fmt.Sprintf("%d:%d", d.Krate, d.Index))
}

func identAtom(id base.Ident) sexp { return atom(id.Name) }

func (p *printer) node(n Node) sexp {
	switch n := n.(type) {
	case *Item, *TraitItem, *ImplItem, *ForeignItem, *Crate, *Synthetic:
		return p.ownerNode(n.(OwnerNode))
	case *Param:
		return p.param(n)
	case *Expr:
		return p.expr(n)
	case *Pat:
		return p.pat(n)
	case *Ty:
		return p.ty(n)
	case *Stmt:
		return p.stmt(n)
	case *Block:
		return p.block(n, nil)
	case *LetStmt:
		return p.local(n)
	case *Arm:
		return p.arm(n)
	case *PathSegment:
		return p.segment(n)
	case *GenericParam:
		return p.genericParam(n)
	case *WherePredicate:
		return p.wherePred(n)
	case *ConstArg:
		return p.constArg(n)
	case *AnonConst:
		return p.anonConst(n)
	case *ConstBlock:
		return p.constBlock(n)
	case *FieldDef:
		return p.fieldDef(n)
	case *Variant:
		return p.variant(n)
	case *VariantData:
		return node(p.head("ctor", n.CtorId), defAtom(n.CtorDef))
	case *PatField:
		return node(p.head("field", n.HirId), identAtom(n.Ident), p.pat(n.Pat))
	case *PatExpr:
		return p.patExpr(n)
	case *ExprField:
		return p.exprField(n)
	case *TraitRef:
		return p.traitRef(n)
	case *OpaqueTy:
		return p.opaque(n)
	case *TyPat:
		return p.tyPat(n)
	case *AssocItemConstraint:
		return p.constraint(n)
	case *InferArg:
		return p.head("_", n.HirId)
	case *UseTree:
		return p.useTree(n)
	case *ConstArgExprField:
		return node(p.head("field", n.HirId), identAtom(n.Field), p.constArg(n.Expr))
	case *ErrNode:
		return atom("<err-node>")
	}
	return atom(fmt.Sprintf("<%T>", n))
}

func (p *printer) bodyRef(id BodyId) sexp {
	if p.opts.Bodies != nil {
		return p.body(p.opts.Bodies.Body(id))
	}
	return atom("body#" + strconv.Itoa(int(id.HirId.Local)))
}

func (p *printer) body(b *Body) sexp {
	xs := []sexp{atom("body")}
	if len(b.Params) > 0 {
		ps := []sexp{atom("params")}
		for _, prm := range b.Params {
			ps = append(ps, p.param(prm))
		}
		xs = append(xs, list(ps...))
	}
	xs = append(xs, p.expr(b.Value))
	return list(xs...)
}

func (p *printer) param(prm *Param) sexp {
	return node(p.head("param", prm.HirId), p.pat(prm.Pat))
}

func (p *printer) ownerNode(o OwnerNode) sexp {
	switch o := o.(type) {
	case *Item:
		return p.item(o)
	case *TraitItem:
		return p.traitItem(o)
	case *ImplItem:
		return p.implItem(o)
	case *ForeignItem:
		return p.foreignItem(o)
	case *Crate:
		return node(atom("crate"), defAtom(o.OwnerId), p.mod(o.Mod))
	case *Synthetic:
		return node(atom("synthetic"), defAtom(o.OwnerId))
	}
	return atom(fmt.Sprintf("<%T>", o))
}

func (p *printer) mod(m *Mod) sexp {
	xs := []sexp{atom("items")}
	for _, id := range m.ItemIds {
		xs = append(xs, defAtom(id.OwnerId))
	}
	return list(xs...)
}

func appendGenerics(xs []sexp, p *printer, g *Generics) []sexp {
	if g == nil || (len(g.Params) == 0 && len(g.Predicates) == 0) {
		return xs
	}
	return append(xs, p.generics(g))
}

func (p *printer) item(it *Item) sexp {
	h := func(name string) []sexp { return []sexp{atom(name), defAtom(it.OwnerId)} }
	switch k := it.Kind.(type) {
	case *ItemExternCrate:
		xs := append(h("extern-crate"), identAtom(k.Ident))
		if k.OrigName != "" {
			xs = append(xs, atom("="+k.OrigName))
		}
		return list(xs...)
	case *UseTree:
		return list(append(h("use"), p.useTreeParts(k)...)...)
	case *ItemStatic:
		xs := h("static")
		if k.Mutbl == Mut {
			xs = append(xs, atom("mut"))
		}
		return list(append(xs, identAtom(k.Ident), p.ty(k.Ty), p.bodyRef(k.Body))...)
	case *ItemConst:
		xs := appendGenerics(append(h("const"), identAtom(k.Ident)), p, k.Generics)
		return list(append(xs, p.ty(k.Ty), p.constRhs(k.Rhs))...)
	case *ItemFn:
		xs := appendGenerics(append(h("fn"), identAtom(k.Ident)), p, k.Generics)
		xs = append(xs, p.sig(&k.Sig, nil))
		if k.HasBody {
			xs = append(xs, p.bodyRef(k.Body))
		} else {
			xs = append(xs, atom("no-body"))
		}
		return list(xs...)
	case *ItemMacro:
		return list(append(h("macro"), identAtom(k.Ident), atom(fmt.Sprintf("kinds=%d", k.Kinds)))...)
	case *ItemMod:
		return list(append(h("mod"), identAtom(k.Ident), p.mod(k.Mod))...)
	case *ItemForeignMod:
		xs := append(h("foreign-mod"), atom(strconv.Quote(k.Abi.String())))
		for _, id := range k.Items {
			xs = append(xs, defAtom(id.OwnerId))
		}
		return list(xs...)
	case *ItemGlobalAsm:
		return list(append(h("global-asm"), p.bodyRef(k.FakeBody))...)
	case *ItemTyAlias:
		xs := appendGenerics(append(h("type"), identAtom(k.Ident)), p, k.Generics)
		return list(append(xs, p.ty(k.Ty))...)
	case *ItemEnum:
		xs := appendGenerics(append(h("enum"), identAtom(k.Ident)), p, k.Generics)
		for _, v := range k.Def.Variants {
			xs = append(xs, p.variant(v))
		}
		return list(xs...)
	case *ItemStruct:
		xs := appendGenerics(append(h("struct"), identAtom(k.Ident)), p, k.Generics)
		return list(append(xs, p.variantData(k.Data)...)...)
	case *ItemUnion:
		xs := appendGenerics(append(h("union"), identAtom(k.Ident)), p, k.Generics)
		return list(append(xs, p.variantData(k.Data)...)...)
	case *ItemTrait:
		xs := h("trait")
		if k.IsAuto == IsAutoYes {
			xs = append(xs, atom("auto"))
		}
		if k.Safety == Unsafe {
			xs = append(xs, atom("unsafe"))
		}
		if k.Constness.IsConst() {
			xs = append(xs, atom(k.Constness.String()))
		}
		if k.ImplRestriction != nil {
			xs = append(xs, list(atom("impl-in"), defAtom(k.ImplRestriction.Module)))
		}
		xs = appendGenerics(append(xs, identAtom(k.Ident)), p, k.Generics)
		if len(k.Bounds) > 0 {
			xs = append(xs, p.bounds(k.Bounds))
		}
		items := []sexp{atom("items")}
		for _, id := range k.Items {
			items = append(items, defAtom(id.OwnerId))
		}
		return list(append(xs, list(items...))...)
	case *ItemTraitAlias:
		xs := h("trait-alias")
		if k.Constness.IsConst() {
			xs = append(xs, atom(k.Constness.String()))
		}
		xs = appendGenerics(append(xs, identAtom(k.Ident)), p, k.Generics)
		return list(append(xs, p.bounds(k.Bounds))...)
	case *Impl:
		xs := appendGenerics(h("impl"), p, k.Generics)
		if k.Constness.IsConst() {
			xs = append(xs, atom(k.Constness.String()))
		}
		if t := k.OfTrait; t != nil {
			if t.Safety == Unsafe {
				xs = append(xs, atom("unsafe"))
			}
			if t.Defaultness.IsDefault() {
				xs = append(xs, atom("default"))
			}
			if t.Polarity == ImplNegative {
				xs = append(xs, atom("!"))
			}
			xs = append(xs, p.traitRef(t.TraitRef), atom("for"))
		}
		xs = append(xs, p.ty(k.SelfTy))
		items := []sexp{atom("items")}
		for _, id := range k.Items {
			items = append(items, defAtom(id.OwnerId))
		}
		return list(append(xs, list(items...))...)
	}
	return atom(fmt.Sprintf("<%T>", it.Kind))
}

func (p *printer) useTreeParts(u *UseTree) []sexp {
	xs := []sexp{p.usePath(u.Prefix)}
	switch u.Kind {
	case UseSingle:
		xs = append(xs, atom("as"), identAtom(u.Ident))
	case UseGlob:
		xs = append(xs, atom("*"))
	case UseNested:
		for _, n := range u.Nested {
			xs = append(xs, node(p.head("nested", n.HirId), append([]sexp{defAtom(n.DefId)}, p.useTreeParts(n.Tree)...)...))
		}
	}
	return xs
}

func (p *printer) useTree(u *UseTree) sexp {
	return list(append([]sexp{atom("use-tree")}, p.useTreeParts(u)...)...)
}

func (p *printer) usePath(u *UsePath) sexp {
	xs := []sexp{atom("use-path")}
	for _, r := range PresentItems(u.Res) {
		xs = append(xs, atom(r.String()))
	}
	for _, s := range u.Segments {
		xs = append(xs, p.segmentShort(s))
	}
	return list(xs...)
}

func (p *printer) traitItem(ti *TraitItem) sexp {
	h := []sexp{atom("trait-item"), defAtom(ti.OwnerId)}
	if ti.Defaultness.IsDefault() {
		h = append(h, atom("default"))
	}
	switch k := ti.Kind.(type) {
	case *TraitItemConst:
		xs := appendGenerics(append(h, atom("const"), identAtom(ti.Ident)), p, ti.Generics)
		xs = append(xs, p.ty(k.Ty))
		if k.Rhs != nil {
			xs = append(xs, p.constRhs(k.Rhs))
		}
		return list(xs...)
	case *TraitItemFn:
		xs := appendGenerics(append(h, atom("fn"), identAtom(ti.Ident)), p, ti.Generics)
		if k.Trait.Provided {
			return list(append(xs, p.sig(&k.Sig, nil), p.bodyRef(k.Trait.Body))...)
		}
		return list(append(xs, p.sig(&k.Sig, k.Trait.ParamIdents), atom("required"))...)
	case *TraitItemType:
		xs := appendGenerics(append(h, atom("type"), identAtom(ti.Ident)), p, ti.Generics)
		if len(k.Bounds) > 0 {
			xs = append(xs, p.bounds(k.Bounds))
		}
		if k.Default != nil {
			xs = append(xs, atom("="), p.ty(k.Default))
		}
		return list(xs...)
	}
	return atom(fmt.Sprintf("<%T>", ti.Kind))
}

func (p *printer) implItem(ii *ImplItem) sexp {
	h := []sexp{atom("impl-item"), defAtom(ii.OwnerId)}
	if ii.ImplKind.Trait {
		if ii.ImplKind.Defaultness.IsDefault() {
			h = append(h, atom("default"))
		}
		h = append(h, list(atom("implements"), defAtom(ii.ImplKind.TraitItemDefId)))
	}
	switch k := ii.Kind.(type) {
	case *ImplItemConst:
		xs := appendGenerics(append(h, atom("const"), identAtom(ii.Ident)), p, ii.Generics)
		return list(append(xs, p.ty(k.Ty), p.constRhs(k.Rhs))...)
	case *ImplItemFn:
		xs := appendGenerics(append(h, atom("fn"), identAtom(ii.Ident)), p, ii.Generics)
		return list(append(xs, p.sig(&k.Sig, nil), p.bodyRef(k.Body))...)
	case *ImplItemType:
		xs := appendGenerics(append(h, atom("type"), identAtom(ii.Ident)), p, ii.Generics)
		return list(append(xs, p.ty(k.Ty))...)
	}
	return atom(fmt.Sprintf("<%T>", ii.Kind))
}

func (p *printer) foreignItem(fi *ForeignItem) sexp {
	h := []sexp{atom("foreign-item"), defAtom(fi.OwnerId)}
	switch k := fi.Kind.(type) {
	case *ForeignItemFn:
		xs := appendGenerics(append(h, atom("fn"), identAtom(fi.Ident)), p, k.Generics)
		return list(append(xs, p.sig(&k.Sig, k.ParamIdents))...)
	case *ForeignItemStatic:
		xs := append(h, atom("static"))
		if k.Safety == Safe {
			xs = append(xs, atom("safe"))
		}
		if k.Mutbl == Mut {
			xs = append(xs, atom("mut"))
		}
		return list(append(xs, identAtom(fi.Ident), p.ty(k.Ty))...)
	case *ForeignItemType:
		return list(append(h, atom("type"), identAtom(fi.Ident))...)
	}
	return atom(fmt.Sprintf("<%T>", fi.Kind))
}

func (p *printer) constRhs(r *ConstItemRhs) sexp {
	if r.Direct != nil {
		return p.constArg(r.Direct)
	}
	return p.bodyRef(r.Body)
}

func (p *printer) sig(s *FnSig, paramIdents []*base.Ident) sexp {
	xs := []sexp{atom("sig")}
	h := s.Header
	if h.Constness.IsConst() {
		xs = append(xs, atom(h.Constness.String()))
	}
	if h.Asyncness.Async {
		xs = append(xs, atom("async"))
	}
	if h.Safety.SafeTargetFeatures {
		xs = append(xs, atom("safe-target-features"))
	} else if h.Safety.Safety == Unsafe {
		xs = append(xs, atom("unsafe"))
	}
	if h.Abi != AbiRust {
		xs = append(xs, atom(strconv.Quote(h.Abi.String())))
	}
	xs = append(xs, p.fnDeclParts(s.Decl, paramIdents)...)
	return list(xs...)
}

func (p *printer) fnDeclParts(d *FnDecl, paramIdents []*base.Ident) []sexp {
	var xs []sexp
	if d.ImplicitSelf != ImplicitSelfNone {
		xs = append(xs, atom([...]string{"", "self", "mut-self", "&self", "&mut-self"}[d.ImplicitSelf]))
	}
	in := []sexp{atom("inputs")}
	for i, t := range d.Inputs {
		if i < len(paramIdents) && paramIdents[i] != nil {
			in = append(in, list(identAtom(*paramIdents[i]), p.ty(t)))
		} else {
			in = append(in, p.ty(t))
		}
	}
	if d.CVariadic {
		in = append(in, atom("..."))
	}
	xs = append(xs, list(in...))
	if d.Splatted >= 0 && d.Splatted < len(d.Inputs) {
		xs = append(xs, atom("splat="+strconv.Itoa(d.Splatted)))
	}
	if d.Output.Ty != nil {
		xs = append(xs, atom("->"), p.ty(d.Output.Ty))
	}
	return xs
}

func (p *printer) generics(g *Generics) sexp {
	xs := []sexp{atom("generics")}
	for _, prm := range g.Params {
		xs = append(xs, p.genericParam(prm))
	}
	for _, pr := range g.Predicates {
		xs = append(xs, p.wherePred(pr))
	}
	return list(xs...)
}

func (p *printer) genericParam(prm *GenericParam) sexp {
	switch k := prm.Kind.(type) {
	case *GenericParamType:
		xs := []sexp{p.head("type-param", prm.HirId), identAtom(prm.Name), defAtom(prm.DefId)}
		if k.Synthetic {
			xs = append(xs, atom("synthetic"))
		}
		if k.Default != nil {
			xs = append(xs, atom("="), p.ty(k.Default))
		}
		return list(xs...)
	case *GenericParamConst:
		xs := []sexp{p.head("const-param", prm.HirId), identAtom(prm.Name), defAtom(prm.DefId), p.ty(k.Ty)}
		if k.Default != nil {
			xs = append(xs, atom("="), p.constArg(k.Default))
		}
		return list(xs...)
	}
	return atom(fmt.Sprintf("<%T>", prm.Kind))
}

func (p *printer) wherePred(pr *WherePredicate) sexp {
	origin := [...]string{"where", "inline", "impl-trait"}[pr.Origin]
	xs := []sexp{p.head("pred", pr.HirId), atom(origin), p.ty(pr.BoundedTy)}
	for _, b := range pr.Bounds {
		xs = append(xs, p.polyTraitRef(b))
	}
	return list(xs...)
}

func (p *printer) bounds(bs []*PolyTraitRef) sexp {
	xs := []sexp{atom("bounds")}
	for _, b := range bs {
		xs = append(xs, p.polyTraitRef(b))
	}
	return list(xs...)
}

func (p *printer) polyTraitRef(b *PolyTraitRef) sexp {
	xs := []sexp{atom("bound")}
	switch b.Modifiers.Constness {
	case BoundConstAlways:
		xs = append(xs, atom("const"))
	case BoundConstMaybe:
		xs = append(xs, atom("[const]"))
	}
	switch b.Modifiers.Polarity {
	case BoundNegative:
		xs = append(xs, atom("!"))
	case BoundMaybe:
		xs = append(xs, atom("?"))
	}
	return list(append(xs, p.traitRef(b.TraitRef))...)
}

func (p *printer) traitRef(t *TraitRef) sexp {
	return p.path(p.head("trait-ref", t.HirRefId), t.Path)
}

func (p *printer) variantData(d *VariantData) []sexp {
	var xs []sexp
	switch d.Kind {
	case VariantStruct:
		xs = append(xs, atom("struct-fields"))
	case VariantTuple:
		xs = append(xs, node(p.head("tuple-ctor", d.CtorId), defAtom(d.CtorDef)))
	case VariantUnit:
		xs = append(xs, node(p.head("unit-ctor", d.CtorId), defAtom(d.CtorDef)))
	}
	for _, f := range d.Fields {
		xs = append(xs, p.fieldDef(f))
	}
	return xs
}

func (p *printer) fieldDef(f *FieldDef) sexp {
	xs := []sexp{p.head("field", f.HirId), identAtom(f.Ident), defAtom(f.DefId)}
	if f.Safety == Unsafe {
		xs = append(xs, atom("unsafe"))
	}
	xs = append(xs, p.ty(f.Ty))
	if f.Default != nil {
		xs = append(xs, atom("="), p.anonConst(f.Default))
	}
	return list(xs...)
}

func (p *printer) variant(v *Variant) sexp {
	xs := []sexp{p.head("variant", v.HirId), identAtom(v.Ident), defAtom(v.DefId)}
	xs = append(xs, p.variantData(v.Data)...)
	if v.DisrExpr != nil {
		xs = append(xs, atom("="), p.anonConst(v.DisrExpr))
	}
	return list(xs...)
}

func (p *printer) anonConst(a *AnonConst) sexp {
	return node(p.head("anon-const", a.HirId), defAtom(a.DefId), p.bodyRef(a.Body))
}

func (p *printer) constBlock(c *ConstBlock) sexp {
	return node(p.head("const-block", c.HirId), defAtom(c.DefId), p.bodyRef(c.Body))
}

// path renders `(HEAD RES seg...)`; segments with generic args become
// `(name args...)`.
func (p *printer) path(h sexp, path *Path) sexp {
	xs := []sexp{h, atom(path.Res.String())}
	for _, s := range path.Segments {
		xs = append(xs, p.segmentShort(s))
	}
	return list(xs...)
}

func (p *printer) segmentShort(s *PathSegment) sexp {
	name := s.Ident.Name
	if p.opts.Ids {
		name += "#" + strconv.Itoa(int(s.HirId.Local))
	}
	if s.Args == nil {
		return atom(name)
	}
	return list(append([]sexp{atom(name)}, p.genericArgs(s.Args)...)...)
}

func (p *printer) segment(s *PathSegment) sexp {
	return list(atom("segment"), p.segmentShort(s), atom(s.Res.String()))
}

func (p *printer) genericArgs(a *GenericArgs) []sexp {
	var xs []sexp
	switch a.Parenthesized {
	case ParenSugar:
		xs = append(xs, atom("paren-sugar"))
	case ParenReturnTypeNotation:
		xs = append(xs, atom("(..)"))
	}
	if len(a.Args) == 0 && len(a.Constraints) == 0 && a.Parenthesized == ParenNo {
		xs = append(xs, atom("<>"))
	}
	for _, arg := range a.Args {
		switch arg := arg.(type) {
		case *Ty:
			xs = append(xs, p.ty(arg))
		case *ConstArg:
			xs = append(xs, p.constArg(arg))
		case *InferArg:
			xs = append(xs, p.head("_", arg.HirId))
		}
	}
	for _, c := range a.Constraints {
		xs = append(xs, p.constraint(c))
	}
	return xs
}

func (p *printer) constraint(c *AssocItemConstraint) sexp {
	name := c.Ident.Name
	xs := []sexp{p.head("constraint", c.HirId)}
	if c.GenArgs != nil && (len(c.GenArgs.Args) > 0 || len(c.GenArgs.Constraints) > 0 || c.GenArgs.Parenthesized != ParenNo) {
		xs = append(xs, list(append([]sexp{atom(name)}, p.genericArgs(c.GenArgs)...)...))
	} else {
		xs = append(xs, atom(name))
	}
	switch k := c.Kind.(type) {
	case *ConstraintEquality:
		xs = append(xs, atom("="))
		switch t := k.Term.(type) {
		case *Ty:
			xs = append(xs, p.ty(t))
		case *ConstArg:
			xs = append(xs, p.constArg(t))
		}
	case *ConstraintBound:
		xs = append(xs, atom(":"))
		for _, b := range k.Bounds {
			xs = append(xs, p.polyTraitRef(b))
		}
	}
	return list(xs...)
}

// qpath renders a qualified path that is itself the node id (path types,
// expressions, pattern expressions, const args).
func (p *printer) qpath(name string, id HirId, q QPath) sexp {
	return p.qpathHead(q, func(prefix string) sexp { return p.head(prefix+name, id) })
}

// qpathOf renders a qualified path that is part of a larger node (struct
// expressions and patterns), without an id.
func (p *printer) qpathOf(q QPath) sexp {
	return p.qpathHead(q, func(prefix string) sexp { return atom(prefix + "path") })
}

func (p *printer) qpathHead(q QPath, head func(prefix string) sexp) sexp {
	switch q := q.(type) {
	case *QPathResolved:
		if q.QSelf == nil {
			return p.path(head(""), q.Path)
		}
		return node(head("q"), p.ty(q.QSelf), atom("as"), p.path(atom("path"), q.Path))
	case *QPathTypeRelative:
		return node(head("type-rel-"), p.ty(q.QSelf), p.segmentShort(q.Segment))
	}
	return atom(fmt.Sprintf("<%T>", q))
}

func (p *printer) ty(t *Ty) sexp {
	h := func(name string) sexp { return p.head(name, t.HirId) }
	switch k := t.Kind.(type) {
	case *TySlice:
		return node(h("slice"), p.ty(k.Elem))
	case *TyArray:
		return node(h("array"), p.ty(k.Elem), p.constArg(k.Len))
	case *TyPtr:
		return node(h("ptr"), atom(k.Mutbl.PtrStr()), p.ty(k.Elem))
	case *TyRef:
		if k.Mutbl == Mut {
			return node(h("ref"), atom("mut"), p.ty(k.Elem))
		}
		return node(h("ref"), p.ty(k.Elem))
	case *FnPtrTy:
		xs := []sexp{h("fn-ptr")}
		if k.Safety == Unsafe {
			xs = append(xs, atom("unsafe"))
		}
		if k.Abi != AbiRust {
			xs = append(xs, atom(strconv.Quote(k.Abi.String())))
		}
		return list(append(xs, p.fnDeclParts(k.Decl, k.ParamIdents)...)...)
	case *UnsafeBinderTy:
		return node(h("unsafe-binder"), p.ty(k.Inner))
	case *TyNever:
		return h("!")
	case *TyTup:
		if len(k.Elems) == 0 {
			return h("()")
		}
		xs := []sexp{h("tup")}
		for _, e := range k.Elems {
			xs = append(xs, p.ty(e))
		}
		return list(xs...)
	case *TyPath:
		return p.qpath("path", t.HirId, k.QPath)
	case *OpaqueTy:
		return p.opaque(k)
	case *TyTraitAscription:
		return node(h("impl-ascription"), p.bounds(k.Bounds))
	case *TyTraitObject:
		name := "dyn"
		if k.Syntax == TraitObjectNone {
			name = "bare-trait-object"
		}
		xs := []sexp{h(name)}
		for _, b := range k.Bounds {
			xs = append(xs, p.polyTraitRef(b))
		}
		return list(xs...)
	case *TyErr:
		return h("<err>")
	case *TyPattern:
		return node(h("pattern-type"), p.ty(k.Base), p.tyPat(k.Pat))
	case *TyFieldOf:
		xs := []sexp{h("field_of"), p.ty(k.Base)}
		if k.Variant != nil {
			xs = append(xs, identAtom(*k.Variant))
		}
		return list(append(xs, identAtom(k.Field))...)
	case *TyView:
		xs := []sexp{h("view"), p.ty(k.Base)}
		for _, f := range k.Fields {
			xs = append(xs, identAtom(f))
		}
		return list(xs...)
	case *TyInfer:
		return h("_")
	}
	return atom(fmt.Sprintf("<%T>", t.Kind))
}

func (p *printer) opaque(o *OpaqueTy) sexp {
	origin := [...]string{"fn-return", "async-fn", "ty-alias"}[o.Origin.Kind]
	xs := []sexp{p.head("opaque", o.HirId), defAtom(o.DefId), list(atom(origin), defAtom(o.Origin.Parent))}
	for _, b := range o.Bounds {
		xs = append(xs, p.polyTraitRef(b))
	}
	return list(xs...)
}

func (p *printer) tyPat(tp *TyPat) sexp {
	h := p.head("ty-pat", tp.HirId)
	switch k := tp.Kind.(type) {
	case *TyPatRange:
		return node(h, p.constArg(k.Start), atom("..="), p.constArg(k.End))
	case *TyPatNotNull:
		return node(h, atom("!null"))
	case *TyPatOr:
		xs := []sexp{h, atom("or")}
		for _, q := range k.Pats {
			xs = append(xs, p.tyPat(q))
		}
		return list(xs...)
	case *TyPatErr:
		return node(h, atom("<err>"))
	}
	return atom(fmt.Sprintf("<%T>", tp.Kind))
}

func (p *printer) constArg(c *ConstArg) sexp {
	h := func(name string) sexp { return p.head(name, c.HirId) }
	switch k := c.Kind.(type) {
	case *ConstArgPath:
		return p.qpath("const-path", c.HirId, k.QPath)
	case *ConstArgAnon:
		return node(h("const"), p.anonConst(k.Anon))
	case *ConstArgInfer:
		return h("_")
	case *ConstArgError:
		return h("<err>")
	case *ConstArgTup:
		xs := []sexp{h("const-tup")}
		for _, e := range k.Elems {
			xs = append(xs, p.constArg(e))
		}
		return list(xs...)
	case *ConstArgStruct:
		xs := []sexp{h("const-struct"), p.qpathOf(k.QPath)}
		for _, f := range k.Fields {
			xs = append(xs, node(p.head("field", f.HirId), identAtom(f.Field), p.constArg(f.Expr)))
		}
		return list(xs...)
	case *ConstArgTupleCall:
		xs := []sexp{h("const-call"), p.qpathOf(k.QPath)}
		for _, a := range k.Args {
			xs = append(xs, p.constArg(a))
		}
		return list(xs...)
	case *ConstArgArray:
		xs := []sexp{h("const-array")}
		for _, a := range k.Elems {
			xs = append(xs, p.constArg(a))
		}
		return list(xs...)
	case *ConstArgLiteral:
		s := k.Lit.String()
		if k.Negated {
			s = "-" + s
		}
		return node(h("const-lit"), atom(s))
	}
	return atom(fmt.Sprintf("<%T>", c.Kind))
}

func labelAtom(l *Label) sexp { return atom(l.Ident.Name) }

func (p *printer) dest(d Destination) []sexp {
	var xs []sexp
	if d.Label != nil {
		xs = append(xs, labelAtom(d.Label))
	}
	if p.opts.Ids && d.TargetId.IsValid() {
		xs = append(xs, atom("->#"+strconv.Itoa(int(d.TargetId.Local))))
	}
	return xs
}

func (p *printer) exprs(xs []sexp, es []*Expr) []sexp {
	for _, e := range es {
		xs = append(xs, p.expr(e))
	}
	return xs
}

func (p *printer) expr(e *Expr) sexp {
	h := func(name string) sexp { return p.head(name, e.HirId) }
	switch k := e.Kind.(type) {
	case *ConstBlock:
		return node(h("const-block"), defAtom(k.DefId), p.bodyRef(k.Body))
	case *ExprArray:
		return list(p.exprs([]sexp{h("array")}, k.Elems)...)
	case *ExprCall:
		return list(p.exprs([]sexp{h("call"), p.expr(k.Fn)}, k.Args)...)
	case *ExprMethodCall:
		return list(p.exprs([]sexp{h("method-call"), p.segmentShort(k.Segment), p.expr(k.Receiver)}, k.Args)...)
	case *ExprUse:
		return node(h("use"), p.expr(k.Expr))
	case *ExprTup:
		if len(k.Elems) == 0 {
			return h("()")
		}
		return list(p.exprs([]sexp{h("tup")}, k.Elems)...)
	case *ExprBinary:
		return node(h(k.Op.Node.AsStr()), p.expr(k.Lhs), p.expr(k.Rhs))
	case *ExprUnary:
		return node(h("unary"+k.Op.AsStr()), p.expr(k.Expr))
	case *ExprLit:
		return node(h("lit"), atom(k.Lit.String()))
	case *ExprCast:
		return node(h("cast"), p.expr(k.Expr), p.ty(k.Ty))
	case *ExprType:
		return node(h("ascribe"), p.expr(k.Expr), p.ty(k.Ty))
	case *ExprDropTemps:
		return node(h("drop-temps"), p.expr(k.Expr))
	case *LetExpr:
		xs := []sexp{h("let"), p.pat(k.Pat)}
		if k.Ty != nil {
			xs = append(xs, p.ty(k.Ty))
		}
		return list(append(xs, atom("="), p.expr(k.Init))...)
	case *ExprIf:
		xs := []sexp{h("if"), p.expr(k.Cond), p.expr(k.Then)}
		if k.Else != nil {
			xs = append(xs, p.expr(k.Else))
		}
		return list(xs...)
	case *ExprLoop:
		xs := []sexp{h("loop")}
		if k.Source != LoopLoop {
			xs = append(xs, atom(k.Source.Name()))
		}
		return list(append(xs, p.block(k.Body, k.Label))...)
	case *ExprMatch:
		xs := []sexp{h("match")}
		if k.Source.Kind != MatchNormal {
			xs = append(xs, atom(k.Source.Name()))
		}
		xs = append(xs, p.expr(k.Scrutinee))
		for _, a := range k.Arms {
			xs = append(xs, p.arm(a))
		}
		return list(xs...)
	case *Closure:
		xs := []sexp{h("closure"), defAtom(k.DefId)}
		switch k.CaptureClause {
		case CaptureByValue:
			xs = append(xs, atom("move"))
		case CaptureByUse:
			xs = append(xs, atom("use"))
		}
		if k.Constness.IsConst() {
			xs = append(xs, atom(k.Constness.String()))
		}
		switch k.Kind.Tag {
		case ClosureCoroutine:
			xs = append(xs, atom(coroutineKindString(k.Kind.Coroutine)))
		case ClosureCoroutineClosure:
			xs = append(xs, atom([...]string{"async", "gen", "async-gen"}[k.Kind.Desugaring]+"-closure"))
		}
		xs = append(xs, list(append([]sexp{atom("decl")}, p.fnDeclParts(k.FnDecl, nil)...)...))
		return list(append(xs, p.bodyRef(k.Body))...)
	case *ExprBlock:
		eh := h("block-expr")
		return p.blockWithId(k.Block, k.Label, &eh)
	case *ExprAssign:
		return node(h("assign"), p.expr(k.Lhs), p.expr(k.Rhs))
	case *ExprAssignOp:
		return node(h(k.Op.Node.AsStr()), p.expr(k.Lhs), p.expr(k.Rhs))
	case *ExprFieldAccess:
		return node(h("field"), p.expr(k.Expr), identAtom(k.Field))
	case *ExprIndex:
		return node(h("index"), p.expr(k.Base), p.expr(k.Index))
	case *ExprPath:
		return p.qpath("path", e.HirId, k.QPath)
	case *ExprAddrOf:
		op := "&"
		switch k.Kind {
		case BorrowRaw:
			op = "&raw-" + k.Mutbl.PtrStr()
		case BorrowPin:
			op = "&pin-" + k.Mutbl.PtrStr()
		default:
			if k.Mutbl == Mut {
				op = "&mut"
			}
		}
		return node(h(op), p.expr(k.Expr))
	case *ExprBreak:
		xs := append([]sexp{h("break")}, p.dest(k.Dest)...)
		if k.Value != nil {
			xs = append(xs, p.expr(k.Value))
		}
		return list(xs...)
	case *ExprContinue:
		return list(append([]sexp{h("continue")}, p.dest(k.Dest)...)...)
	case *ExprRet:
		if k.Value == nil {
			return list(h("return"))
		}
		return node(h("return"), p.expr(k.Value))
	case *ExprBecome:
		return node(h("become"), p.expr(k.Expr))
	case *InlineAsm:
		return p.inlineAsm(h("asm"), k)
	case *ExprOffsetOf:
		xs := []sexp{h("offset_of"), p.ty(k.Container)}
		for _, f := range k.Fields {
			xs = append(xs, identAtom(f))
		}
		return list(xs...)
	case *ExprStruct:
		xs := []sexp{h("struct"), p.qpathOf(k.QPath)}
		for _, f := range k.Fields {
			xs = append(xs, p.exprField(f))
		}
		switch k.Tail.Kind {
		case StructTailBase:
			xs = append(xs, list(atom(".."), p.expr(k.Tail.Base)))
		case StructTailDefaultFields:
			xs = append(xs, atom(".."))
		}
		return list(xs...)
	case *ExprRepeat:
		return node(h("repeat"), p.expr(k.Elem), p.constArg(k.Count))
	case *ExprYield:
		name := "yield"
		if k.Source.Await {
			name = "yield-await"
		}
		return node(h(name), p.expr(k.Value))
	case *ExprUnsafeBinderCast:
		name := "wrap-binder"
		if k.Kind == UnsafeBinderUnwrap {
			name = "unwrap-binder"
		}
		xs := []sexp{h(name), p.expr(k.Expr)}
		if k.Ty != nil {
			xs = append(xs, p.ty(k.Ty))
		}
		return list(xs...)
	case *ExprErr:
		return list(h("<err>"))
	}
	return atom(fmt.Sprintf("<%T>", e.Kind))
}

func coroutineKindString(k CoroutineKind) string {
	if !k.Desugared {
		if k.Mov == Static {
			return "static-coroutine"
		}
		return "coroutine"
	}
	d := [...]string{"async", "gen", "async-gen"}[k.Desugaring]
	return d + "-" + [...]string{"block", "closure", "fn"}[k.Source]
}

func (p *printer) inlineAsm(h sexp, a *InlineAsm) sexp {
	var tmpl strings.Builder
	for _, pc := range a.Template {
		if pc.IsPlaceholder {
			tmpl.WriteString("{" + strconv.Itoa(pc.OperandIdx))
			if pc.Modifier != 0 {
				tmpl.WriteString(":" + string(pc.Modifier))
			}
			tmpl.WriteString("}")
		} else {
			tmpl.WriteString(pc.String)
		}
	}
	xs := []sexp{h, atom(strconv.Quote(tmpl.String()))}
	reg := func(r InlineAsmRegOrRegClass) sexp {
		if r.IsClass {
			return atom(r.Name)
		}
		return atom(strconv.Quote(r.Name))
	}
	optExpr := func(e *Expr) sexp {
		if e == nil {
			return atom("_")
		}
		return p.expr(e)
	}
	for _, op := range a.Operands {
		switch o := op.Op.(type) {
		case *AsmIn:
			xs = append(xs, list(atom("in"), reg(o.Reg), p.expr(o.Expr)))
		case *AsmOut:
			xs = append(xs, list(atom(lateName("out", o.Late)), reg(o.Reg), optExpr(o.Expr)))
		case *AsmInOut:
			xs = append(xs, list(atom(lateName("inout", o.Late)), reg(o.Reg), p.expr(o.Expr)))
		case *AsmSplitInOut:
			xs = append(xs, list(atom(lateName("inout", o.Late)), reg(o.Reg), p.expr(o.InExpr), atom("=>"), optExpr(o.OutExpr)))
		case *AsmConst:
			xs = append(xs, list(atom("const"), p.constBlock(o.AnonConst)))
		case *AsmSymFn:
			xs = append(xs, list(atom("sym-fn"), p.expr(o.Expr)))
		case *AsmSymStatic:
			xs = append(xs, list(atom("sym-static"), defAtom(o.DefId)))
		case *AsmLabel:
			xs = append(xs, list(atom("label"), p.block(o.Block, nil)))
		}
	}
	if a.Options != 0 {
		xs = append(xs, atom(fmt.Sprintf("options=%#x", uint16(a.Options))))
	}
	return list(xs...)
}

func lateName(s string, late bool) string {
	if late {
		return "late" + s
	}
	return s
}

func (p *printer) exprField(f *ExprField) sexp {
	return node(p.head("field", f.HirId), identAtom(f.Ident), p.expr(f.Expr))
}

func (p *printer) arm(a *Arm) sexp {
	xs := []sexp{p.head("arm", a.HirId), p.pat(a.Pat)}
	if a.Guard != nil {
		xs = append(xs, list(atom("if"), p.expr(a.Guard)))
	}
	return list(append(xs, p.expr(a.Body))...)
}

func (p *printer) block(b *Block, label *Label) sexp {
	return p.blockWithId(b, label, nil)
}

// blockWithId renders a block; for a block expression, exprHead is the
// expression's head, printed before the block's own head.
func (p *printer) blockWithId(b *Block, label *Label, exprHead *sexp) sexp {
	var xs []sexp
	if exprHead != nil && p.opts.Ids {
		xs = append(xs, *exprHead)
	}
	xs = append(xs, p.head("block", b.HirId))
	if label != nil {
		xs = append(xs, labelAtom(label))
	}
	if b.Rules.Unsafe {
		if b.Rules.Source == CompilerGenerated {
			xs = append(xs, atom("unsafe-generated"))
		} else {
			xs = append(xs, atom("unsafe"))
		}
	}
	if b.TargetedByBreak {
		xs = append(xs, atom("breakable"))
	}
	for _, s := range b.Stmts {
		xs = append(xs, p.stmt(s))
	}
	if b.Expr != nil {
		xs = append(xs, p.expr(b.Expr))
	}
	return list(xs...)
}

func (p *printer) stmt(s *Stmt) sexp {
	switch k := s.Kind.(type) {
	case *LetStmt:
		return p.local(k)
	case *StmtItem:
		return node(p.head("item-stmt", s.HirId), defAtom(k.Item.OwnerId))
	case *StmtExpr:
		return node(p.head("expr-stmt", s.HirId), p.expr(k.Expr))
	case *StmtSemi:
		return node(p.head("semi", s.HirId), p.expr(k.Expr))
	}
	return atom(fmt.Sprintf("<%T>", s.Kind))
}

func (p *printer) local(l *LetStmt) sexp {
	name := "let"
	if l.Super {
		name = "super-let"
	}
	xs := []sexp{p.head(name, l.HirId)}
	if l.Source != LocalNormal {
		xs = append(xs, atom([...]string{"", "async-fn", "await", "assign-desugar", "contract"}[l.Source]))
	}
	xs = append(xs, p.pat(l.Pat))
	if l.Ty != nil {
		xs = append(xs, atom(":"), p.ty(l.Ty))
	}
	if l.Init != nil {
		xs = append(xs, atom("="), p.expr(l.Init))
	}
	if l.Els != nil {
		xs = append(xs, list(atom("else"), p.block(l.Els, nil)))
	}
	return list(xs...)
}

func dotDot(xs []sexp, pats []sexp, d DotDotPos) []sexp {
	pos, ok := d.Pos()
	for i, s := range pats {
		if ok && i == pos {
			xs = append(xs, atom(".."))
		}
		xs = append(xs, s)
	}
	if ok && pos == len(pats) {
		xs = append(xs, atom(".."))
	}
	return xs
}

func (p *printer) pats(ps []*Pat) []sexp {
	var xs []sexp
	for _, q := range ps {
		xs = append(xs, p.pat(q))
	}
	return xs
}

func (p *printer) pat(pt *Pat) sexp {
	h := func(name string) sexp { return p.head(name, pt.HirId) }
	switch k := pt.Kind.(type) {
	case *PatMissing:
		return h("<missing>")
	case *PatWild:
		return h("_")
	case *PatBinding:
		xs := []sexp{h("bind")}
		if prefix := strings.TrimSpace(k.Mode.PrefixStr()); prefix != "" {
			xs = append(xs, atom(strings.ReplaceAll(prefix, " ", "-")))
		}
		xs = append(xs, identAtom(k.Ident))
		if p.opts.Ids && k.VarHirId != pt.HirId {
			xs = append(xs, atom("var#"+strconv.Itoa(int(k.VarHirId.Local))))
		}
		if k.Sub != nil {
			xs = append(xs, atom("@"), p.pat(k.Sub))
		}
		return list(xs...)
	case *PatStruct:
		xs := []sexp{h("pat-struct"), p.qpathOf(k.QPath)}
		for _, f := range k.Fields {
			xs = append(xs, node(p.head("field", f.HirId), identAtom(f.Ident), p.pat(f.Pat)))
		}
		if k.HasRest {
			xs = append(xs, atom(".."))
		}
		return list(xs...)
	case *PatTupleStruct:
		return list(dotDot([]sexp{h("pat-tuple-struct"), p.qpathOf(k.QPath)}, p.pats(k.Pats), k.DotDot)...)
	case *PatOr:
		return list(append([]sexp{h("or")}, p.pats(k.Pats)...)...)
	case *PatNever:
		return h("!")
	case *PatTuple:
		return list(dotDot([]sexp{h("pat-tuple")}, p.pats(k.Pats), k.DotDot)...)
	case *PatDeref:
		return node(h("deref"), p.pat(k.Sub))
	case *PatRef:
		op := "&"
		if k.Pinned == Pinned {
			op += "pin-" + k.Mutbl.PtrStr()
		} else if k.Mutbl == Mut {
			op += "mut"
		}
		return node(h(op), p.pat(k.Sub))
	case *PatExpr:
		return p.patExprWithPat(h("expr-pat"), k)
	case *PatGuard:
		return node(h("guard"), p.pat(k.Sub), p.expr(k.Cond))
	case *PatRange:
		lo, hi := atom("_"), atom("_")
		if k.Lo != nil {
			lo = p.patExpr(k.Lo)
		}
		if k.Hi != nil {
			hi = p.patExpr(k.Hi)
		}
		return node(h("range"), lo, atom(k.End.String()), hi)
	case *PatSlice:
		xs := append([]sexp{h("pat-slice")}, p.pats(k.Before)...)
		if k.Slice != nil {
			xs = append(xs, list(atom(".."), p.pat(k.Slice)))
		}
		return list(append(xs, p.pats(k.After)...)...)
	case *PatErr:
		return h("<err>")
	}
	return atom(fmt.Sprintf("<%T>", pt.Kind))
}

// patExprWithPat renders a PatKind::Expr: the pattern's head (when ids are
// shown) followed by the PatExpr.
func (p *printer) patExprWithPat(h sexp, e *PatExpr) sexp {
	if !p.opts.Ids {
		return p.patExpr(e)
	}
	return node(h, p.patExpr(e))
}

func (p *printer) patExpr(e *PatExpr) sexp {
	switch k := e.Kind.(type) {
	case *PatExprLit:
		s := k.Lit.String()
		if k.Negated {
			s = "-" + s
		}
		return node(p.head("lit", e.HirId), atom(s))
	case *PatExprPath:
		return p.qpath("path", e.HirId, k.QPath)
	}
	return atom(fmt.Sprintf("<%T>", e.Kind))
}
