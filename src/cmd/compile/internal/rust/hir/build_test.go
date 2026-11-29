package hir

import (
	"cmd/compile/internal/rust/base"
)

// ob builds the nodes of one owner, handing out local ids in the order the
// test asks for them.
type ob struct {
	owner  base.DefId
	next   ItemLocalId
	bodies map[ItemLocalId]*Body
}

func newOB(owner base.DefId) *ob {
	return &ob{owner: owner, bodies: map[ItemLocalId]*Body{}}
}

func (b *ob) id() HirId {
	b.next++
	return HirId{Owner: b.owner, Local: b.next}
}

func did(k, i uint32) base.DefId { return base.DefId{Krate: base.CrateNum(k), Index: base.DefIndex(i)} }

func ident(name string) base.Ident { return base.Ident{Name: name} }

// seg allocates a segment id.
func (b *ob) seg(name string, res Res) *PathSegment {
	return NewPathSegment(ident(name), b.id(), res)
}

// path builds a path, allocating one id per segment in order.
func (b *ob) path(res Res, names ...string) *Path {
	p := &Path{Res: res}
	for _, n := range names {
		p.Segments = append(p.Segments, b.seg(n, res))
	}
	return p
}

// tyPath allocates the type id then the segment ids.
func (b *ob) tyPath(res Res, names ...string) *Ty {
	id := b.id()
	return &Ty{HirId: id, Kind: &TyPath{QPath: &QPathResolved{Path: b.path(res, names...)}}}
}

func (b *ob) prim(name string) *Ty {
	p, _ := PrimTyFromName(name)
	return b.tyPath(PrimRes(p), name)
}

// pathExpr allocates the expr id then the segment ids.
func (b *ob) pathExpr(res Res, names ...string) *Expr {
	id := b.id()
	return &Expr{HirId: id, Kind: &ExprPath{QPath: &QPathResolved{Path: b.path(res, names...)}}}
}

func (b *ob) local(name string, binding *Pat) *Expr {
	return b.pathExpr(LocalRes(binding.HirId), name)
}

func intLit(v uint64, suffix string) Lit {
	l := Lit{Kind: LitInt, Int: base.U128From64(v)}
	if suffix != "" {
		if u, ok := PrimTyFromName(suffix); ok {
			if ut, ok := u.UintTy(); ok {
				l.IntType = LitIntType{Kind: LitIntUnsigned, Uint: ut}
			} else if it, ok := u.IntTy(); ok {
				l.IntType = LitIntType{Kind: LitIntSigned, Int: it}
			}
		}
	}
	return l
}

func (b *ob) lit(v uint64, suffix string) *Expr {
	return &Expr{HirId: b.id(), Kind: &ExprLit{Lit: intLit(v, suffix)}}
}

func (b *ob) bind(name string, mode BindingMode) *Pat {
	id := b.id()
	return &Pat{HirId: id, Kind: &PatBinding{Mode: mode, VarHirId: id, Ident: ident(name)}, DefaultBindingModes: true}
}

func (b *ob) poly(res Res, name string) *PolyTraitRef {
	id := b.id()
	return &PolyTraitRef{TraitRef: &TraitRef{HirRefId: id, Path: b.path(res, name)}}
}

func traitRes(d base.DefId) Res  { return DefRes(Kind(base.DefTrait), d) }
func structRes(d base.DefId) Res { return DefRes(Kind(base.DefStruct), d) }

// Definitions used by the tests.
var (
	defFoo     = did(0, 10)
	defT       = did(0, 11)
	defClosure = did(0, 12)
	defPoint   = did(0, 20)
	defPointX  = did(0, 21)
	defPointY  = did(0, 22)
	defVec     = did(1, 5)
	defClone   = did(1, 6)
	defCopy    = did(1, 7)
	defShape   = did(0, 30)
	defArea    = did(0, 31)
	defAreaFn  = did(0, 32)
	defDescr   = did(0, 33)
	defImpl    = did(0, 40)
	defImplTy  = did(0, 41)
	defImplFn  = did(0, 42)
	defEnum    = did(0, 50)
	defStatic  = did(0, 60)
	defOption  = did(1, 8)
	defSome    = did(1, 9)
	defNone    = did(1, 10)
)

// fooOwner builds, allocating ids in rustc's visit order:
//
//	fn foo<T: Clone>(x: T, v: Vec<T>) -> usize where T: Copy {
//	    let mut n = 0usize;
//	    if n == 0 { n = 1; } else { n += 2; }
//	    match v.len() { 0 => n, len @ 1..=5 if len > 2 => len, _ => 3 };
//	    loop { break; }
//	    let c = |a: usize| a + n;
//	    let p = Point { x: 1, y: c(2) };
//	    v.iter().count()
//	}
//
// It returns the item, its bodies and pointers to interesting nodes.
type fooNodes struct {
	item                *Item
	bodies              map[ItemLocalId]*Body
	letN, letC          *LetStmt
	patN, patX, patV    *Pat
	assignN             *Expr
	closure             *Expr
	closureBody         *Body
	breakE, loopE       *Expr
	matchE              *Expr
	structE             *Expr
	ifCond              *Expr
	rangePat, bindLen   *Pat
	countCall, segCount *Expr
	lenSeg              *PathSegment
	n                   int
}

func buildFoo() *fooNodes {
	b := newOB(defFoo)
	f := &fooNodes{}
	tParam := DefRes(Kind(base.DefTyParam), defT)

	// walk_fn: decl first.
	inT := b.tyPath(tParam, "T")
	vecId := b.id()
	vecSeg := b.seg("Vec", structRes(defVec))
	vecSeg.Args = &GenericArgs{Args: []GenericArg{b.tyPath(tParam, "T")}}
	inVec := &Ty{HirId: vecId, Kind: &TyPath{QPath: &QPathResolved{Path: &Path{Res: structRes(defVec), Segments: []*PathSegment{vecSeg}}}}}
	out := b.prim("usize")
	decl := &FnDecl{Inputs: []*Ty{inT, inVec}, Output: FnRetTy{Ty: out}, Splatted: -1}

	// then generics.
	param := &GenericParam{HirId: b.id(), DefId: defT, Name: ident("T"), Kind: &GenericParamType{}}
	predId := b.id()
	pred1 := &WherePredicate{HirId: predId, Origin: OriginGenericParam, BoundedTy: b.tyPath(tParam, "T")}
	pred1.Bounds = []*PolyTraitRef{b.poly(traitRes(defClone), "Clone")}
	predId2 := b.id()
	pred2 := &WherePredicate{HirId: predId2, Origin: OriginWhereClause, BoundedTy: b.tyPath(tParam, "T")}
	pred2.Bounds = []*PolyTraitRef{b.poly(traitRes(defCopy), "Copy")}
	generics := &Generics{Params: []*GenericParam{param}, Predicates: []*WherePredicate{pred1, pred2}, HasWhereClausePredicates: true}

	// then the body.
	paramX := &Param{HirId: b.id()}
	f.patX = b.bind("x", BindingNone)
	paramX.Pat = f.patX
	paramV := &Param{HirId: b.id()}
	f.patV = b.bind("v", BindingNone)
	paramV.Pat = f.patV

	blockExprId := b.id()
	block := &Block{HirId: b.id()}

	// let mut n = 0usize;
	s1 := &Stmt{HirId: b.id()}
	init := b.lit(0, "usize")
	f.letN = &LetStmt{Init: init, HirId: b.id()}
	f.patN = b.bind("n", BindingMut)
	f.letN.Pat = f.patN
	s1.Kind = f.letN

	// if n == 0 { n = 1; } else { n += 2; }
	s2 := &Stmt{HirId: b.id()}
	ifE := &Expr{HirId: b.id()}
	f.ifCond = &Expr{HirId: b.id()}
	cmp := &Expr{HirId: b.id()}
	cmpL := b.local("n", f.patN)
	cmpR := b.lit(0, "")
	cmp.Kind = &ExprBinary{Op: BinOp{Node: BinEq}, Lhs: cmpL, Rhs: cmpR}
	f.ifCond.Kind = &ExprDropTemps{Expr: cmp}
	thenE := &Expr{HirId: b.id()}
	thenB := &Block{HirId: b.id()}
	thenS := &Stmt{HirId: b.id()}
	f.assignN = &Expr{HirId: b.id()}
	one := b.lit(1, "")
	f.assignN.Kind = &ExprAssign{Rhs: one, Lhs: b.local("n", f.patN)}
	thenS.Kind = &StmtSemi{Expr: f.assignN}
	thenB.Stmts = []*Stmt{thenS}
	thenE.Kind = &ExprBlock{Block: thenB}
	elseE := &Expr{HirId: b.id()}
	elseB := &Block{HirId: b.id()}
	elseS := &Stmt{HirId: b.id()}
	addAssign := &Expr{HirId: b.id()}
	two := b.lit(2, "")
	addAssign.Kind = &ExprAssignOp{Op: AssignOp{Node: AddAssign}, Rhs: two, Lhs: b.local("n", f.patN)}
	elseS.Kind = &StmtSemi{Expr: addAssign}
	elseB.Stmts = []*Stmt{elseS}
	elseE.Kind = &ExprBlock{Block: elseB}
	ifE.Kind = &ExprIf{Cond: f.ifCond, Then: thenE, Else: elseE}
	s2.Kind = &StmtExpr{Expr: ifE}

	// match v.len() { 0 => n, len @ 1..=5 if len > 2 => len, _ => 3 };
	s3 := &Stmt{HirId: b.id()}
	f.matchE = &Expr{HirId: b.id()}
	mc := &Expr{HirId: b.id()}
	f.lenSeg = b.seg("len", ErrRes)
	mc.Kind = &ExprMethodCall{Segment: f.lenSeg, Receiver: b.local("v", f.patV)}
	arm1 := &Arm{HirId: b.id()}
	p1 := &Pat{HirId: b.id(), DefaultBindingModes: true}
	pe1 := &PatExpr{HirId: b.id(), Kind: &PatExprLit{Lit: intLit(0, "")}}
	p1.Kind = pe1
	arm1.Pat = p1
	arm1.Body = b.local("n", f.patN)
	arm2 := &Arm{HirId: b.id()}
	f.bindLen = b.bind("len", BindingNone)
	f.rangePat = &Pat{HirId: b.id(), DefaultBindingModes: true}
	lo := &PatExpr{HirId: b.id(), Kind: &PatExprLit{Lit: intLit(1, "")}}
	hi := &PatExpr{HirId: b.id(), Kind: &PatExprLit{Lit: intLit(5, "")}}
	f.rangePat.Kind = &PatRange{Lo: lo, Hi: hi, End: RangeIncluded}
	f.bindLen.Kind.(*PatBinding).Sub = f.rangePat
	arm2.Pat = f.bindLen
	guard := &Expr{HirId: b.id()}
	gl := b.local("len", f.bindLen)
	gr := b.lit(2, "")
	guard.Kind = &ExprBinary{Op: BinOp{Node: BinGt}, Lhs: gl, Rhs: gr}
	arm2.Guard = guard
	arm2.Body = b.local("len", f.bindLen)
	arm3 := &Arm{HirId: b.id()}
	arm3.Pat = &Pat{HirId: b.id(), Kind: &PatWild{}, DefaultBindingModes: true}
	arm3.Body = b.lit(3, "")
	f.matchE.Kind = &ExprMatch{Scrutinee: mc, Arms: []*Arm{arm1, arm2, arm3}}
	s3.Kind = &StmtSemi{Expr: f.matchE}

	// loop { break; }
	s4 := &Stmt{HirId: b.id()}
	f.loopE = &Expr{HirId: b.id()}
	loopB := &Block{HirId: b.id()}
	brS := &Stmt{HirId: b.id()}
	f.breakE = &Expr{HirId: b.id(), Kind: &ExprBreak{Dest: Destination{TargetId: f.loopE.HirId}}}
	brS.Kind = &StmtSemi{Expr: f.breakE}
	loopB.Stmts = []*Stmt{brS}
	f.loopE.Kind = &ExprLoop{Body: loopB, Source: LoopLoop}
	s4.Kind = &StmtExpr{Expr: f.loopE}

	// let c = |a: usize| a + n;
	s5 := &Stmt{HirId: b.id()}
	f.closure = &Expr{HirId: b.id()}
	cin := b.prim("usize")
	cParam := &Param{HirId: b.id()}
	patA := b.bind("a", BindingNone)
	cParam.Pat = patA
	sum := &Expr{HirId: b.id()}
	sum.Kind = &ExprBinary{Op: BinOp{Node: BinAdd}, Lhs: b.local("a", patA), Rhs: b.local("n", f.patN)}
	f.closureBody = &Body{Params: []*Param{cParam}, Value: sum}
	b.bodies[sum.HirId.Local] = f.closureBody
	f.closure.Kind = &Closure{DefId: defClosure, FnDecl: &FnDecl{Inputs: []*Ty{cin}, Splatted: -1}, Body: f.closureBody.Id()}
	f.letC = &LetStmt{Init: f.closure, HirId: b.id()}
	f.letC.Pat = b.bind("c", BindingNone)
	s5.Kind = f.letC

	// let p = Point { x: 1, y: c(2) };
	s6 := &Stmt{HirId: b.id()}
	f.structE = &Expr{HirId: b.id()}
	sp := b.path(structRes(defPoint), "Point")
	fx := &ExprField{HirId: b.id(), Ident: ident("x")}
	fx.Expr = b.lit(1, "")
	fy := &ExprField{HirId: b.id(), Ident: ident("y")}
	call := &Expr{HirId: b.id()}
	callee := b.local("c", f.letC.Pat)
	call.Kind = &ExprCall{Fn: callee, Args: []*Expr{b.lit(2, "")}}
	fy.Expr = call
	f.structE.Kind = &ExprStruct{QPath: &QPathResolved{Path: sp}, Fields: []*ExprField{fx, fy}}
	letP := &LetStmt{Init: f.structE, HirId: b.id()}
	letP.Pat = b.bind("p", BindingNone)
	s6.Kind = letP

	// v.iter().count()
	f.countCall = &Expr{HirId: b.id()}
	countSeg := b.seg("count", ErrRes)
	iterCall := &Expr{HirId: b.id()}
	iterSeg := b.seg("iter", ErrRes)
	iterCall.Kind = &ExprMethodCall{Segment: iterSeg, Receiver: b.local("v", f.patV)}
	f.countCall.Kind = &ExprMethodCall{Segment: countSeg, Receiver: iterCall}
	f.segCount = iterCall

	block.Stmts = []*Stmt{s1, s2, s3, s4, s5, s6}
	block.Expr = f.countCall
	blockExpr := &Expr{HirId: blockExprId, Kind: &ExprBlock{Block: block}}
	body := &Body{Params: []*Param{paramX, paramV}, Value: blockExpr}
	b.bodies[blockExpr.HirId.Local] = body

	f.item = &Item{OwnerId: defFoo, Kind: &ItemFn{
		Sig:      FnSig{Decl: decl},
		Ident:    ident("foo"),
		Generics: generics,
		Body:     body.Id(),
		HasBody:  true,
	}}
	f.bodies = b.bodies
	f.n = int(b.next) + 1
	return f
}

// buildShape builds the owners of
//
//	trait Shape { type Area: Copy; fn describe(&self) -> usize { 0 } }
func buildShape() (trait *Item, area *TraitItem, describe *TraitItem, descrBodies map[ItemLocalId]*Body, nArea, nDescr int) {
	tb := newOB(defShape)
	_ = tb
	trait = &Item{OwnerId: defShape, Kind: &ItemTrait{
		Ident:    ident("Shape"),
		Generics: EmptyGenerics,
		Items:    []TraitItemId{{OwnerId: defArea}, {OwnerId: defDescr}},
	}}

	ab := newOB(defArea)
	area = &TraitItem{Ident: ident("Area"), OwnerId: defArea, Generics: EmptyGenerics,
		Kind: &TraitItemType{Bounds: []*PolyTraitRef{ab.poly(traitRes(defCopy), "Copy")}}}

	db := newOB(defDescr)
	out := db.prim("usize")
	selfParam := &Param{HirId: db.id()}
	selfParam.Pat = db.bind("self", BindingNone)
	val := &Expr{HirId: db.id()}
	blk := &Block{HirId: db.id()}
	blk.Expr = db.lit(0, "")
	val.Kind = &ExprBlock{Block: blk}
	body := &Body{Params: []*Param{selfParam}, Value: val}
	db.bodies[val.HirId.Local] = body
	selfTy := &Ty{HirId: db.id(), Kind: &TyRef{Elem: nil}}
	selfTy.Kind.(*TyRef).Elem = db.tyPath(SelfTyParamRes(defShape), "Self")
	describe = &TraitItem{Ident: ident("describe"), OwnerId: defDescr, Generics: EmptyGenerics,
		Kind: &TraitItemFn{
			Sig:   FnSig{Decl: &FnDecl{Inputs: []*Ty{selfTy}, Output: FnRetTy{Ty: out}, ImplicitSelf: ImplicitSelfRefImm, Splatted: -1}},
			Trait: TraitFn{Provided: true, Body: body.Id()},
		}}
	return trait, area, describe, db.bodies, int(ab.next) + 1, int(db.next) + 1
}

// buildImpl builds `impl Shape for Point { type Area = u32; }`.
func buildImpl() (impl *Item, implTy *ImplItem, nImpl, nTy int) {
	b := newOB(defImpl)
	tr := &TraitRef{HirRefId: b.id()}
	tr.Path = b.path(traitRes(defShape), "Shape")
	self := b.tyPath(SelfTyAliasRes(defImpl, true), "Point")
	impl = &Item{OwnerId: defImpl, Kind: &Impl{
		Generics: EmptyGenerics,
		OfTrait:  &TraitImplHeader{TraitRef: tr},
		SelfTy:   self,
		Items:    []ImplItemId{{OwnerId: defImplTy}},
	}}
	ib := newOB(defImplTy)
	implTy = &ImplItem{Ident: ident("Area"), OwnerId: defImplTy, Generics: EmptyGenerics,
		Kind:     &ImplItemType{Ty: ib.prim("u32")},
		ImplKind: ImplItemImplKind{Trait: true, TraitItemDefId: defArea}}
	return impl, implTy, int(b.next) + 1, int(ib.next) + 1
}

// buildEnum builds `enum E { A = 1, B(u8), C { f: u8 } }`.
func buildEnum() (*Item, map[ItemLocalId]*Body, int) {
	b := newOB(defEnum)
	va := &Variant{Ident: ident("A"), HirId: b.id(), DefId: did(0, 51)}
	va.Data = &VariantData{Kind: VariantUnit, CtorId: b.id(), CtorDef: did(0, 52)}
	disr := &AnonConst{HirId: b.id(), DefId: did(0, 53)}
	dv := b.lit(1, "")
	b.bodies[dv.HirId.Local] = &Body{Value: dv}
	disr.Body = BodyId{HirId: dv.HirId}
	va.DisrExpr = disr
	vb := &Variant{Ident: ident("B"), HirId: b.id(), DefId: did(0, 54)}
	vb.Data = &VariantData{Kind: VariantTuple, CtorId: b.id(), CtorDef: did(0, 55)}
	f0 := &FieldDef{HirId: b.id(), Ident: ident("0"), DefId: did(0, 56)}
	f0.Ty = b.prim("u8")
	vb.Data.Fields = []*FieldDef{f0}
	vc := &Variant{Ident: ident("C"), HirId: b.id(), DefId: did(0, 57)}
	vc.Data = &VariantData{Kind: VariantStruct}
	ff := &FieldDef{HirId: b.id(), Ident: ident("f"), DefId: did(0, 58)}
	ff.Ty = b.prim("u8")
	vc.Data.Fields = []*FieldDef{ff}
	return &Item{OwnerId: defEnum, Kind: &ItemEnum{Ident: ident("E"), Generics: EmptyGenerics,
		Def: EnumDef{Variants: []*Variant{va, vb, vc}}}}, b.bodies, int(b.next) + 1
}

// bodySlice returns the bodies of a body map (in any order).
func bodySlice(m map[ItemLocalId]*Body) []*Body {
	s := make([]*Body, 0, len(m))
	for _, b := range m {
		s = append(s, b)
	}
	return s
}

// indexTest indexes an owner as NewOwnerInfo does and returns its nodes
// and the parenting of nested owners.
func indexTest(o OwnerNode, bodies map[ItemLocalId]*Body, n int) (*OwnerNodes, map[base.DefId]ItemLocalId) {
	info := NewOwnerInfo(o, n, bodySlice(bodies), AttributeMap{}, nil)
	par := map[base.DefId]ItemLocalId{}
	for _, p := range info.parenting {
		par[p.def] = p.local
	}
	return info.Nodes, par
}
