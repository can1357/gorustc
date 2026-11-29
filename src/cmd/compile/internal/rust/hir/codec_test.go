package hir

import (
	"errors"
	"fmt"
	"internal/testenv"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/syntax"
)

func rawHooks() RawCodecHooks {
	return RawCodecHooks{syntax.RawSpanHooks{Ids: &syntax.AttrIdGenerator{}}}
}

// testOwners indexes the hand-built owners of the other tests.
func testOwners(t *testing.T) map[string]*OwnerInfo {
	t.Helper()
	out := map[string]*OwnerInfo{}
	add := func(name string, o OwnerNode, bodies map[ItemLocalId]*Body, n int) {
		out[name] = NewOwnerInfo(o, n, bodySlice(bodies), AttributeMap{}, nil)
	}
	f := buildFoo()
	doc := func(text string) *syntax.Attribute {
		return &syntax.Attribute{Kind: syntax.AttrDocComment, Doc: text, Span: base.Span{Lo: 5, Hi: 9}}
	}
	out["foo"] = NewOwnerInfo(f.item, f.n, bodySlice(f.bodies),
		NewAttributeMap([]ItemLocalId{f.letN.HirId.Local, 0},
			[][]*syntax.Attribute{{doc(" a let")}, {doc(" the fn"), doc(" more")}},
			[]DefinedOpaque{{DefId: did(0, 91)}}),
		[]TraitMapEntry{{Local: f.countCall.HirId.Local, Traits: []TraitCandidate{{DefId: defClone, ImportIds: []base.DefId{did(0, 90)}}, {DefId: defCopy, LintAmbiguous: true}}}})
	trait, area, describe, db, na, nd := buildShape()
	add("trait", trait, nil, 1)
	add("area", area, nil, na)
	add("describe", describe, db, nd)
	impl, it, ni, nt := buildImpl()
	add("impl", impl, nil, ni)
	add("implTy", it, nil, nt)
	e, eb, ne := buildEnum()
	add("enum", e, eb, ne)
	add("crate", &Crate{OwnerId: did(0, 0), Mod: &Mod{ItemIds: []ItemId{{OwnerId: defFoo}}}}, nil, 1)
	out["synthetic"] = &OwnerInfo{Nodes: NewSyntheticOwner(did(0, 95))}
	return out
}

func TestOwnerCodecRoundtrip(t *testing.T) {
	h := rawHooks()
	for name, info := range testOwners(t) {
		b := EncodeOwner(info, h, EncodeStore)
		got := DecodeOwner(b, h)
		if want, have := PrintOwner(info.Nodes), PrintOwner(got.Nodes); want != have {
			t.Errorf("%s: printed owner differs:\nwant %s\nhave %s", name, want, have)
		}
		wantAttrs, gotAttrs := info.Attrs, got.Attrs
		info.Attrs, got.Attrs = AttributeMap{}, AttributeMap{}
		if !reflect.DeepEqual(info, got) {
			t.Errorf("%s: decoded owner is not deeply equal to the original", name)
		}
		info.Attrs, got.Attrs = wantAttrs, gotAttrs
		if !reflect.DeepEqual(wantAttrs.DefineOpaque, gotAttrs.DefineOpaque) {
			t.Errorf("%s: define_opaque differs", name)
		}
		wk, wv := wantAttrs.All()
		gk, gv := gotAttrs.All()
		if len(wk) != len(gk) {
			t.Errorf("%s: %d nodes with attributes, want %d", name, len(gk), len(wk))
		}
		for i := range min(len(wk), len(gk)) {
			if wk[i] != gk[i] || len(wv[i]) != len(gv[i]) {
				t.Errorf("%s: attributes of node %d differ", name, wk[i])
				continue
			}
			for j := range wv[i] {
				if a, b := wv[i][j], gv[i][j]; a.Kind != b.Kind || a.Doc != b.Doc || a.Style != b.Style || a.Span != b.Span {
					t.Errorf("%s: attribute %d of node %d differs", name, j, wk[i])
				}
			}
		}
		if gotAttrs.Get(0) != nil && &gotAttrs.Get(0)[0] != &gotAttrs.Get(0)[0] {
			t.Errorf("%s: lazily decoded attributes are not memoized", name)
		}
		if b2 := EncodeOwner(got, h, EncodeStore); string(b2) != string(b) {
			t.Errorf("%s: re-encoding the decoded owner gives different bytes", name)
		}
	}
}

// TestOwnerCodecVariants roundtrips a sample of every modeled variant of
// every rustc enum (the samples of the coverage checklist) through the
// generated codec.
func TestOwnerCodecVariants(t *testing.T) {
	h := rawHooks()
	owner := did(0, 1)
	info := &OwnerInfo{Nodes: &OwnerNodes{Owner: owner, nodes: make([]Node, 1), parents: make([]ItemLocalId, 1)}}
	for key, sample := range coverage {
		if _, absent := sample.(string); absent {
			continue
		}
		enum := key[:strings.Index(key, "::")]
		e := newOwnerEnc(info, h, EncodeStore)
		var dec func(d *ownerDec) any
		switch enum {
		case "ItemKind":
			e.enc_ItemKind(sample.(ItemKind))
			dec = func(d *ownerDec) any { return d.dec_ItemKind() }
		case "ExprKind":
			e.enc_ExprKind(sample.(ExprKind))
			dec = func(d *ownerDec) any { return d.dec_ExprKind() }
		case "PatKind":
			e.enc_PatKind(sample.(PatKind))
			dec = func(d *ownerDec) any { return d.dec_PatKind() }
		case "TyKind":
			e.enc_TyKind(sample.(TyKind))
			dec = func(d *ownerDec) any { return d.dec_TyKind() }
		case "StmtKind":
			e.enc_StmtKind(sample.(StmtKind))
			dec = func(d *ownerDec) any { return d.dec_StmtKind() }
		case "QPath":
			e.enc_QPath(sample.(QPath))
			dec = func(d *ownerDec) any { return d.dec_QPath() }
		case "GenericArg":
			e.enc_GenericArg(sample.(GenericArg))
			dec = func(d *ownerDec) any { return d.dec_GenericArg() }
		case "Node":
			// Nodes are encoded through the tree, not as a sum type.
			e.release()
			continue
		case "OwnerNode":
			e.enc_OwnerNode(sample.(OwnerNode))
			dec = func(d *ownerDec) any { return d.dec_OwnerNode() }
		case "Res":
			var r Res
			switch k := sample.(ResKind); k {
			case ResDef:
				r = DefRes(Kind(base.DefFn), did(2, 3))
			case ResPrimTy:
				r = PrimRes(PrimF128)
			case ResSelfTyParam, ResSelfCtor:
				r = Res{Kind: k, DefId: did(2, 3)}
			case ResSelfTyAlias:
				r = SelfTyAliasRes(did(2, 3), true)
			case ResLocal:
				r = LocalRes(HirId{Owner: owner, Local: 0})
			case ResNonMacroAttr:
				r = NonMacroAttrRes(NonMacroAttrTool, "n")
			case ResOpenMod:
				r = OpenModRes("n")
			default:
				r = Res{Kind: k}
			}
			sample = r
			e.res(&r)
			dec = func(d *ownerDec) any { var v Res; d.res(&v); return v }
		case "DefKind":
			dk, ok := sample.(DefKind)
			if !ok {
				dk = Kind(sample.(base.DefKind))
			}
			sample = dk
			e.enc_DefKind(&dk)
			dec = func(d *ownerDec) any { var v DefKind; d.dec_DefKind(&v); return v }
		case "TraitItemKind":
			e.enc_TraitItemKind(sample.(TraitItemKind))
			dec = func(d *ownerDec) any { return d.dec_TraitItemKind() }
		case "ImplItemKind":
			e.enc_ImplItemKind(sample.(ImplItemKind))
			dec = func(d *ownerDec) any { return d.dec_ImplItemKind() }
		case "ForeignItemKind":
			e.enc_ForeignItemKind(sample.(ForeignItemKind))
			dec = func(d *ownerDec) any { return d.dec_ForeignItemKind() }
		case "GenericParamKind":
			e.enc_GenericParamKind(sample.(GenericParamKind))
			dec = func(d *ownerDec) any { return d.dec_GenericParamKind() }
		case "GenericBound":
			e.enc_PolyTraitRef(sample.(*PolyTraitRef))
			dec = func(d *ownerDec) any { v := new(PolyTraitRef); d.dec_PolyTraitRef(v); return v }
		case "WherePredicateKind":
			e.enc_WherePredicate(sample.(*WherePredicate))
			dec = func(d *ownerDec) any { v := new(WherePredicate); d.dec_WherePredicate(v); return v }
		case "ConstArgKind":
			e.enc_ConstArgKind(sample.(ConstArgKind))
			dec = func(d *ownerDec) any { return d.dec_ConstArgKind() }
		case "PatExprKind":
			e.enc_PatExprKind(sample.(PatExprKind))
			dec = func(d *ownerDec) any { return d.dec_PatExprKind() }
		case "TyPatKind":
			e.enc_TyPatKind(sample.(TyPatKind))
			dec = func(d *ownerDec) any { return d.dec_TyPatKind() }
		case "InlineAsmOperand":
			e.enc_InlineAsmOperand(sample.(InlineAsmOperand))
			dec = func(d *ownerDec) any { return d.dec_InlineAsmOperand() }
		default:
			t.Fatalf("%s: no codec check for enum %s", key, enum)
		}
		b := append([]byte(nil), e.w.Bytes()...)
		e.release()
		d := &ownerDec{r: codec.NewReader(b), buf: b, h: h, owner: owner, bodies: nil}
		got := dec(d)
		if !d.r.Done() {
			t.Errorf("%s: %d bytes left after decoding", key, len(b)-d.r.Pos())
		}
		if !reflect.DeepEqual(got, sample) {
			t.Errorf("%s: roundtrip mismatch:\n got %#v\nwant %#v", key, got, sample)
		}
	}
}

// TestOwnerCodecCorruptInput decodes every proper prefix and every
// one-byte corruption of the test owners: each must decode or panic with a
// *codec.Error.
func TestOwnerCodecCorruptInput(t *testing.T) {
	h := rawHooks()
	decode := func(what string, b []byte, mustFail bool) {
		defer func() {
			r := recover()
			if r == nil {
				if mustFail {
					t.Fatalf("%s: decoded", what)
				}
				return
			}
			var ce *codec.Error
			if err, ok := r.(error); ok && errors.As(err, &ce) {
				return
			}
			t.Fatalf("%s: want a *codec.Error panic, got %v", what, r)
		}()
		info := DecodeOwner(b, h)
		for _, id := range info.Nodes.BodyIds() {
			info.Nodes.Body(id)
		}
		info.Attrs.All() // decodes the attributes
	}
	for name, info := range testOwners(t) {
		b := EncodeOwner(info, h, EncodeStore)
		for n := range len(b) {
			decode(fmt.Sprintf("%s: prefix of %d/%d bytes", name, n, len(b)), b[:n], true)
		}
		for i := range b {
			for _, x := range []byte{0x01, 0x80, 0xff} {
				c := slices.Clone(b)
				c[i] ^= x
				decode(fmt.Sprintf("%s: byte %d ^ %#x", name, i, x), c, false)
			}
		}
	}
}

// spanHooks decodes spans as consecutive positions after base and maps
// DefIds through def-path hashes made up from crate and index.
type spanHooks struct {
	RawCodecHooks
	base, next base.Pos
}

func (s *spanHooks) DecodeSpan(r *codec.Reader) base.Span {
	sp := s.RawSpanHooks.DecodeSpan(r)
	if sp.IsDummy() {
		return sp
	}
	s.next += 3
	return base.Span{Lo: s.base + s.next, Hi: s.base + s.next + 2}
}

func testDPH(d base.DefId) uint64 { return uint64(d.Krate)<<32 | uint64(d.Index) ^ 0x9e3779b97f4a7c15 }

// spannedFoo returns foo with every span set, starting at base in a file
// of sm.
func spannedFoo(t *testing.T, sm *base.SourceMap, at base.Pos, edit func(f *fooNodes)) *OwnerInfo {
	f := buildFoo()
	if edit != nil {
		edit(f)
	}
	info := NewOwnerInfo(f.item, f.n, bodySlice(f.bodies), AttributeMap{}, nil)
	// Give every span a position: encode with spans marked non-dummy, then
	// decode assigning positions.
	mark := markHooks{rawHooks()}
	b := EncodeOwner(info, mark, EncodeStore)
	h := &spanHooks{RawCodecHooks: rawHooks(), base: at}
	out := DecodeOwner(b, h)
	it := out.OwnerNode().(*Item)
	it.Span = base.Span{Lo: at, Hi: at + 10000}
	return out
}

// markHooks writes every span as non-dummy.
type markHooks struct{ RawCodecHooks }

func (markHooks) EncodeSpan(w *codec.Writer, sp base.Span) {
	syntax.RawSpanHooks{}.EncodeSpan(w, base.Span{Lo: 1, Hi: 2})
}

func hashOf(t *testing.T, sm *base.SourceMap, info *OwnerInfo, mode EncodeMode) [16]byte {
	h := &StableHashHooks{Sources: sm, Base: OwnerSpan(info.OwnerNode()), DefPathHash: testDPH,
		CtxtHash: func(base.SyntaxCtxt) [16]byte { t.Fatal("unexpected context"); return [16]byte{} }}
	return HashOwner(info, h, mode)
}

func TestOwnerHash(t *testing.T) {
	sm := base.NewSourceMap()
	f := sm.AddFile("/x/lib.rs", make([]byte, 50000), 0, base.Edition2024)
	a := spannedFoo(t, sm, f.Start+100, nil)
	full := hashOf(t, sm, a, EncodeHash)
	sig := hashOf(t, sm, a, EncodeSignatureHash)
	body := hashOf(t, sm, a, EncodeBodyHash)
	if hashOf(t, sm, a, EncodeHash) != full {
		t.Fatal("hash is not deterministic")
	}
	if full == sig || full == body || sig == body {
		t.Fatal("hash modes coincide")
	}
	// The same owner further down the file (text inserted above it).
	shifted := spannedFoo(t, sm, f.Start+7000, nil)
	if hashOf(t, sm, shifted, EncodeHash) != full || hashOf(t, sm, shifted, EncodeSignatureHash) != sig {
		t.Error("hash changed when the owner moved within its file")
	}
	// A body edit changes the full and body hashes, not the signature.
	bodyEdit := spannedFoo(t, sm, f.Start+100, func(f *fooNodes) {
		f.letN.Init.Kind.(*ExprLit).Lit.Int = base.U128From64(7)
	})
	if hashOf(t, sm, bodyEdit, EncodeHash) == full || hashOf(t, sm, bodyEdit, EncodeBodyHash) == body {
		t.Error("body edit did not change the full/body hash")
	}
	if hashOf(t, sm, bodyEdit, EncodeSignatureHash) != sig {
		t.Error("body edit changed the signature hash")
	}
	// A signature edit changes the signature hash, not the body hash.
	sigEdit := spannedFoo(t, sm, f.Start+100, func(f *fooNodes) {
		f.item.Kind.(*ItemFn).Sig.Header.Constness = ConstnessConst
	})
	if hashOf(t, sm, sigEdit, EncodeSignatureHash) == sig {
		t.Error("signature edit did not change the signature hash")
	}
	if hashOf(t, sm, sigEdit, EncodeBodyHash) != body {
		t.Error("signature edit changed the body hash")
	}
	// Local id numbering does not leak: renumbering the owner's ids (here:
	// one extra unused id at the end is impossible, so compare against an
	// owner whose ids were allocated in a different order) keeps the hash.
	if hashOf(t, sm, renumbered(t, a), EncodeHash) != full {
		t.Error("hash depends on local id numbering")
	}
}

// renumbered returns a copy of info whose local ids are reversed
// (owner node stays 0).
func renumbered(t *testing.T, info *OwnerInfo) *OwnerInfo {
	n := info.Nodes.NumNodes()
	b := EncodeOwner(info, rawHooks(), EncodeStore)
	got := DecodeOwner(b, rawHooks())
	m := func(l ItemLocalId) ItemLocalId {
		if l == 0 || int(l) >= n {
			return l
		}
		return ItemLocalId(n) - l
	}
	v := &relabel{m: m, owner: info.Nodes.Owner}
	v.Self = v
	bodies := map[ItemLocalId]*Body{}
	for _, b := range got.Nodes.bodies {
		bodies[m(b.Value.HirId.Local)] = b
	}
	v.Bodies = bodyMap(bodies)
	v.VisitItem(got.OwnerNode().(*Item))
	return NewOwnerInfo(got.OwnerNode(), n, bodySlice(bodies), got.Attrs, got.traits)
}

type bodyMap map[ItemLocalId]*Body

func (m bodyMap) Body(id BodyId) *Body { return m[id.HirId.Local] }

// relabel rewrites every HirId of the owner in place.
type relabel struct {
	VisitorBase
	m     func(ItemLocalId) ItemLocalId
	owner base.DefId
	seen  map[*HirId]bool
}

func (v *relabel) fix(id *HirId) {
	if v.seen == nil {
		v.seen = map[*HirId]bool{}
	}
	if id.Owner == v.owner && !v.seen[id] {
		v.seen[id] = true
		id.Local = v.m(id.Local)
	}
}

func (v *relabel) VisitExpr(e *Expr) {
	switch k := e.Kind.(type) {
	case *ExprBreak:
		v.fix(&k.Dest.TargetId)
	case *ExprContinue:
		v.fix(&k.Dest.TargetId)
	case *Closure:
		v.fix(&k.Body.HirId)
	}
	v.fix(&e.HirId)
	WalkExpr(v, e)
}
func (v *relabel) VisitPat(p *Pat) {
	if b, ok := p.Kind.(*PatBinding); ok {
		v.fix(&b.VarHirId)
	}
	v.fix(&p.HirId)
	WalkPat(v, p)
}
func (v *relabel) VisitPath(p *Path, id HirId) {
	if p.Res.Kind == ResLocal {
		id := p.Res.LocalHirId()
		v.fix(&id)
		p.Res = LocalRes(id)
	}
	WalkPath(v, p)
}
func (v *relabel) VisitPathSegment(s *PathSegment) {
	if s.Res.Kind == ResLocal {
		id := s.Res.LocalHirId()
		v.fix(&id)
		s.Res = LocalRes(id)
	}
	v.fix(&s.HirId)
	WalkPathSegment(v, s)
}
func (v *relabel) VisitTy(t *Ty)         { v.fix(&t.HirId); WalkTy(v, t) }
func (v *relabel) VisitParam(p *Param)   { v.fix(&p.HirId); WalkParam(v, p) }
func (v *relabel) VisitBlock(b *Block)   { v.fix(&b.HirId); WalkBlock(v, b) }
func (v *relabel) VisitStmt(s *Stmt)     { v.fix(&s.HirId); WalkStmt(v, s) }
func (v *relabel) VisitLocal(l *LetStmt) { v.fix(&l.HirId); WalkLocal(v, l) }
func (v *relabel) VisitArm(a *Arm)       { v.fix(&a.HirId); WalkArm(v, a) }
func (v *relabel) VisitPatExpr(e *PatExpr) {
	v.fix(&e.HirId)
	WalkPatExpr(v, e)
}
func (v *relabel) VisitExprField(f *ExprField)       { v.fix(&f.HirId); WalkExprField(v, f) }
func (v *relabel) VisitGenericParam(p *GenericParam) { v.fix(&p.HirId); WalkGenericParam(v, p) }
func (v *relabel) VisitWherePredicate(p *WherePredicate) {
	v.fix(&p.HirId)
	WalkWherePredicate(v, p)
}
func (v *relabel) VisitTraitRef(r *TraitRef) { v.fix(&r.HirRefId); WalkTraitRef(v, r) }
func (v *relabel) VisitItem(i *Item) {
	if f, ok := i.Kind.(*ItemFn); ok {
		v.fix(&f.Body.HirId)
	}
	WalkItem(v, i)
}

func TestCodecGenUpToDate(t *testing.T) {
	testenv.MustHaveGoRun(t)
	cmd := exec.Command(testenv.GoToolPath(t), "run", "./internal/codecgen", "-check")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("codec_gen.go is stale (run `go generate` in package hir): %v\n%s", err, out)
	}
}

// Example of the encoded size of the test owners, for reference.
func TestOwnerCodecSizes(t *testing.T) {
	h := rawHooks()
	var lines []string
	for name, info := range testOwners(t) {
		lines = append(lines, fmt.Sprintf("%s:%d nodes/%d bytes", name, info.Nodes.NumNodes(), len(EncodeOwner(info, h, EncodeStore))))
	}
	t.Log(strings.Join(lines, " "))
}
