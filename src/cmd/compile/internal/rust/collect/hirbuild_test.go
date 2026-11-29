package collect

// A test-only front end for item signatures: a small lexer and parser for
// a subset of Rust (items, generics, bounds, types, a few expressions)
// that allocates DefIds in middle like the def collector and lowers each
// owner to HIR with name resolution, serving hir_owner, attrs,
// hir_crate_items, lang items, features and visibility through fake
// providers. It lets the collect tests be written as Rust source that is
// also compiled by real rustc for the expected values (testdata/collect).

import (
	"fmt"
	"strings"
	"testing"
	"unicode"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/ty"
)

// ---- lexer ----

type rtok struct {
	kind byte // 'i' ident, 'l' lifetime, 'n' number, 's' string, 'c' char, 'p' punct, 0 EOF
	text string
	pos  int
}

func rlex(src string) []rtok {
	var out []rtok
	puncts := []string{"::", "->", "=>", "..=", "...", "..", "&&", "||", "==", "!=", "<=", ">=", "+=", "-="}
	i := 0
	for i < len(src) {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			j := strings.Index(src[i+2:], "*/")
			i += j + 4
		case c == '_' || unicode.IsLetter(rune(c)):
			j := i
			for j < len(src) && (src[j] == '_' || unicode.IsLetter(rune(src[j])) || unicode.IsDigit(rune(src[j]))) {
				j++
			}
			out = append(out, rtok{'i', src[i:j], i})
			i = j
		case c >= '0' && c <= '9':
			j := i
			for j < len(src) && (src[j] == '_' || unicode.IsLetter(rune(src[j])) || unicode.IsDigit(rune(src[j]))) {
				j++
			}
			out = append(out, rtok{'n', src[i:j], i})
			i = j
		case c == '"':
			j := i + 1
			for src[j] != '"' {
				if src[j] == '\\' {
					j++
				}
				j++
			}
			out = append(out, rtok{'s', src[i : j+1], i})
			i = j + 1
		case c == '\'':
			if i+2 < len(src) && src[i+2] == '\'' {
				out = append(out, rtok{'c', src[i : i+3], i})
				i += 3
				continue
			}
			j := i + 1
			for j < len(src) && (src[j] == '_' || unicode.IsLetter(rune(src[j])) || unicode.IsDigit(rune(src[j]))) {
				j++
			}
			out = append(out, rtok{'l', src[i:j], i})
			i = j
		default:
			matched := false
			for _, p := range puncts {
				if strings.HasPrefix(src[i:], p) {
					out = append(out, rtok{'p', p, i})
					i += len(p)
					matched = true
					break
				}
			}
			if !matched {
				out = append(out, rtok{'p', string(c), i})
				i++
			}
		}
	}
	return append(out, rtok{0, "", len(src)})
}

// ---- AST ----

type aSeg struct {
	name string
	args *aArgs
	pos  int
}

type aPath struct {
	segs []aSeg
	pos  int
}

type aArgs struct {
	args        []aGenArg
	constraints []aConstraint
	paren       bool
	hasLt       bool // a lifetime argument was written
	inputs      []*aTy
	output      *aTy
}

type aGenArg struct {
	ty  *aTy
	ct  *aExpr // const argument written as a block or literal
	inf bool
}

type aConstraint struct {
	name   string
	args   *aArgs
	eqTy   *aTy
	eqCt   *aExpr
	bounds []aBound
}

type aBound struct {
	path     aPath
	polarity hir.BoundPolarity
	pos      int
}

type aTy struct {
	kind   string // path qpath ref ptr slice array tuple never fn dyn impl infer
	path   aPath
	qself  *aTy
	mut    bool
	elem   *aTy
	length *aExpr
	elems  []*aTy
	bounds []aBound
	fn     *aFnDecl
	unsafe bool
	abi    string
	def    base.DefId // impl: opaque or synthetic param
	pos    int
	end    int
}

type aExpr struct {
	kind   string // lit path neg closure async const block unit
	lit    string
	path   aPath
	inner  *aExpr
	def    base.DefId
	params []aParam
	ret    *aTy
	args   []*aExpr
	pos    int
}

type aParam struct {
	name string
	ty   *aTy
	self string // "", "self", "&self", "&mut self"
}

type aFnDecl struct {
	params   []aParam
	ret      *aTy
	variadic bool
	// Lifetimes mentioned in the inputs and in the output.
	inputs, output map[string]bool
}

type aGenParam struct {
	name     string
	isConst  bool
	ty       *aTy
	def      base.DefId
	bounds   []aBound
	tyDef    *aTy
	ctDef    *aExpr
	synth    bool
	pos      int
	lifetime bool
	hasLt    bool // lifetime bounds were written
}

type aWhere struct {
	ty     *aTy
	bounds []aBound
	hasLt  bool // lifetime bounds were written
	pos    int
}

type aGenerics struct {
	params []*aGenParam
	where  []aWhere
	// lts are the lifetime parameters; bounded those mentioned in bounds
	// and where clauses; early the early-bound count.
	lts     []string
	bounded map[string]bool
	early   int
}

type aField struct {
	name string
	ty   *aTy
	def  base.DefId
	dflt *aExpr
}

type aVariant struct {
	name   string
	def    base.DefId
	shape  hir.VariantDataKind
	fields []*aField
	ctor   base.DefId
	disc   *aExpr
	attrs  string
}

type aItem struct {
	kind     string // struct enum union trait traitalias impl fn tyalias const static extern mod
	name     string
	def      base.DefId
	attrs    string
	gen      *aGenerics
	shape    hir.VariantDataKind
	fields   []*aField
	ctor     base.DefId
	variants []*aVariant
	bounds   []aBound
	items    []*aItem
	trait    *aPath
	negative bool
	selfTy   *aTy
	fn       *aFnDecl
	body     *aExpr
	hasBody  bool
	ty       *aTy
	value    *aExpr
	unsafe   bool
	auto     bool
	isConst  bool
	isAsync  bool
	dflt     bool
	abi      string
	mut      bool
	pos      int
	parent   *aItem
	asyncDef base.DefId // async fn: opaque
	asyncBdy base.DefId // async fn: body coroutine
}

// ---- program ----

type rsProg struct {
	t        testing.TB
	tcx      *middle.Ctxt
	src      string
	toks     []rtok
	p        int
	root     base.DefId
	attrs    map[base.DefId][]*syntax.Attribute
	owners   map[base.DefId]*hir.OwnerInfo
	items    *middle.ModuleItems
	lang     *middle.LangItems
	features []string
	all      []*aItem
	byDef    map[base.DefId]*aItem
	typeNS   map[string]base.DefId
	valueNS  map[string]base.DefId
	exprDefs []base.DefId    // closures etc. with attributes
	ltSink   map[string]bool // records the lifetimes consumed, if set
	// implHeader is the generics of the impl whose header is being parsed
	// (fresh `'_` and `&T` lifetimes are counted in its early field).
	implHeader *aGenerics
	ltCount    int        // lifetimes consumed so far
	curGen     *aGenerics // generics of the item being parsed
}

// lifetime consumes a lifetime token, recording it in ltSink; `'_` in an
// impl header is a fresh lifetime parameter of the impl.
func (p *rsProg) lifetime() {
	t := p.next()
	p.ltCount++
	if p.implHeader != nil && t.text == "'_" {
		p.implHeader.early++
	}
	if p.ltSink != nil {
		p.ltSink[t.text] = true
	}
}

// earlyBound computes the early-bound lifetime count of an item's
// generics: all of them, except for fns the ones mentioned in no bound and
// constrained by the inputs (rustc is_late_bound_map, without its
// projection subtleties).
func (g *aGenerics) earlyBound(fn *aFnDecl) {
	for _, lt := range g.lts {
		if fn == nil || g.bounded[lt] || !fn.inputs[lt] {
			g.early++
		}
	}
}

// newRsProg parses src as the root module of crate 0 and installs the fake
// providers plus collect's providers on a fresh compilation.
func newRsProg(t testing.TB, src string) *rsProg {
	g := &session.Graph{Crates: []*session.Crate{{Num: 0, Name: "a", Edition: base.Edition2024, Cfg: session.NewCfgSet()}}}
	// The source file starts at position 1, as the spans built by this
	// front end assume (span(pos) = pos+1).
	sm := base.NewSourceMap()
	sm.AddFile("a.rs", []byte(src), 0, base.Edition2024)
	tcx := middle.New(&session.Session{Graph: g, Sources: sm})
	p := &rsProg{t: t, tcx: tcx, src: src, toks: rlex(src),
		attrs: map[base.DefId][]*syntax.Attribute{}, owners: map[base.DefId]*hir.OwnerInfo{},
		items: &middle.ModuleItems{}, lang: middle.NewLangItems(), byDef: map[base.DefId]*aItem{},
		typeNS: map[string]base.DefId{}, valueNS: map[string]base.DefId{}}
	p.root = tcx.CreateCrateRoot(0, base.Span{})
	p.items.CrateRoot = p.root
	p.items.Submodules = []base.DefId{p.root}
	var crateAttrs []string
	for p.is("#") && p.peekN(1).text == "!" {
		crateAttrs = append(crateAttrs, p.attrText())
	}
	p.attrs[p.root] = attrsParse(t, strings.Join(crateAttrs, "\n"))
	for _, a := range p.attrs[p.root] {
		if a.HasName("feature") {
			l, _ := a.MetaItemList()
			for i := range l {
				n, _ := l[i].Name()
				p.features = append(p.features, n)
			}
		}
	}
	var top []*aItem
	for !p.eof() {
		top = append(top, p.parseItem(nil, p.root))
	}
	var rootIds []hir.ItemId
	for _, it := range top {
		rootIds = append(rootIds, hir.ItemId{OwnerId: it.def})
	}
	p.owners[p.root] = p.finishOwner(&hir.Crate{OwnerId: p.root, Mod: &hir.Mod{ItemIds: rootIds}}, newHB(p.root))
	for _, it := range p.all {
		p.lowerOwner(it)
	}
	p.serve()
	return p
}

func (p *rsProg) serve() {
	tcx := p.tcx
	Provide()
	middle.TraitImplsByTraitInCrateQuery.ProvideFor(tcx, traitImplsByTraitInCrate)
	middle.AttrsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) []*syntax.Attribute { return p.attrs[d] })
	middle.HirOwnerQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *hir.OwnerInfo {
		if o, ok := p.owners[d]; ok {
			return o
		}
		return nil
	})
	middle.HirCrateItemsQuery.ProvideFor(tcx, func(*middle.Ctxt, base.CrateNum) *middle.ModuleItems { return p.items })
	middle.HirModuleItemsQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) *middle.ModuleItems { return p.items })
	feats := middle.NewFeatures(p.features)
	middle.CrateFeaturesQuery.ProvideFor(tcx, func(*middle.Ctxt, base.CrateNum) *middle.Features { return feats })
	middle.LangItemsQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) *middle.LangItems { return p.lang })
	middle.VisibilityQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) ty.Visibility { return ty.VisPublic })
	middle.AllDiagnosticItemsQuery.ProvideFor(tcx, func(*middle.Ctxt, struct{}) *middle.DiagnosticItems { return middle.NewDiagnosticItems() })
}

// ---- parser helpers ----

func (p *rsProg) tok() rtok        { return p.toks[p.p] }
func (p *rsProg) peekN(n int) rtok { return p.toks[min(p.p+n, len(p.toks)-1)] }
func (p *rsProg) eof() bool        { return p.tok().kind == 0 }
func (p *rsProg) is(s string) bool { return p.tok().text == s && p.tok().kind != 's' }
func (p *rsProg) next() rtok       { t := p.toks[p.p]; p.p++; return t }
func (p *rsProg) span(pos int) base.Span {
	return base.Span{Lo: base.Pos(pos + 1), Hi: base.Pos(pos + 2)}
}

func (p *rsProg) fail(format string, args ...any) {
	t := p.tok()
	line := strings.Count(p.src[:t.pos], "\n") + 1
	p.t.Fatalf("rsparse line %d near %q: %s", line, t.text, fmt.Sprintf(format, args...))
}

func (p *rsProg) eat(s string) bool {
	if p.is(s) {
		p.p++
		return true
	}
	return false
}

func (p *rsProg) expect(s string) {
	if !p.eat(s) {
		p.fail("expected %q", s)
	}
}

// eatGt consumes one `>`, splitting `>>`/`>=` tokens.
func (p *rsProg) eatGt() bool {
	t := p.tok()
	switch t.text {
	case ">":
		p.p++
		return true
	case ">=":
		p.toks[p.p] = rtok{'p', "=", t.pos + 1}
		return true
	}
	return false
}

func (p *rsProg) ident() string {
	t := p.next()
	if t.kind != 'i' {
		p.p--
		p.fail("expected identifier")
	}
	return t.text
}

// attrText consumes one attribute `#[..]`/`#![..]` and returns its text.
func (p *rsProg) attrText() string {
	start := p.tok().pos
	p.expect("#")
	p.eat("!")
	p.expect("[")
	depth := 1
	for depth > 0 {
		t := p.next()
		switch t.text {
		case "[":
			depth++
		case "]":
			depth--
		}
	}
	return p.src[start : p.toks[p.p-1].pos+1]
}

func (p *rsProg) def(parent base.DefId, k base.DefKind, name string, pos int) base.DefId {
	var data ty.DefPathData
	switch k {
	case base.DefImpl:
		data = ty.DefPathData{Kind: ty.DPImpl}
	case base.DefForeignMod:
		data = ty.DefPathData{Kind: ty.DPForeignMod}
	case base.DefClosure:
		data = ty.DefPathData{Kind: ty.DPClosure}
	case base.DefCtor:
		data = ty.DefPathData{Kind: ty.DPCtor}
	case base.DefAnonConst, base.DefInlineConst:
		data = ty.DefPathData{Kind: ty.DPAnonConst}
	case base.DefOpaqueTy:
		data = ty.DefPathData{Kind: ty.DPOpaqueTy}
	case base.DefMod, base.DefStruct, base.DefEnum, base.DefUnion, base.DefTrait, base.DefTraitAlias,
		base.DefVariant, base.DefTyAlias, base.DefForeignTy, base.DefAssocTy, base.DefTyParam:
		data = ty.DefPathData{Kind: ty.DPTypeNs, Name: name}
	default:
		data = ty.DefPathData{Kind: ty.DPValueNs, Name: name}
	}
	return p.tcx.CreateDef(parent, data, middle.DefData{Kind: k, Span: p.span(pos)})
}

// ---- items ----

func (p *rsProg) parseItem(parent *aItem, parentDef base.DefId) *aItem {
	var attrs []string
	for p.is("#") {
		attrs = append(attrs, p.attrText())
	}
	if p.eat("pub") {
		if p.is("(") {
			for !p.eat(")") {
				p.next()
			}
		}
	}
	it := &aItem{attrs: strings.Join(attrs, "\n"), pos: p.tok().pos, parent: parent}
	for {
		switch {
		case p.eat("unsafe"):
			it.unsafe = true
			continue
		case p.eat("auto"):
			it.auto = true
			continue
		case p.is("default") && p.peekN(1).kind == 'i':
			p.next()
			it.dflt = true
			continue
		case p.is("const") && (p.peekN(1).text == "fn" || p.peekN(1).text == "trait" || p.peekN(1).text == "unsafe" || p.peekN(1).text == "impl"):
			p.next()
			it.isConst = true
			continue
		case p.is("async") && p.peekN(1).text == "fn":
			p.next()
			it.isAsync = true
			continue
		case p.is("extern") && p.peekN(1).kind == 's' && p.peekN(2).text == "fn":
			p.next()
			it.abi = strings.Trim(p.next().text, `"`)
			continue
		}
		break
	}
	kw := p.next().text
	inTrait := parent != nil && parent.kind == "trait"
	inImpl := parent != nil && parent.kind == "impl"
	inExtern := parent != nil && parent.kind == "extern"
	assoc := inTrait || inImpl
	switch kw {
	case "struct", "union":
		it.kind = kw
		it.name = p.ident()
		k := base.DefStruct
		if kw == "union" {
			k = base.DefUnion
		}
		it.def = p.def(parentDef, k, it.name, it.pos)
		it.gen = p.parseGenerics(it.def)
		if p.is("(") {
			it.shape = hir.VariantTuple
			it.fields = p.parseTupleFields(it.def)
			it.gen.where = append(it.gen.where, p.parseWhere(it.def)...)
			p.expect(";")
		} else {
			it.gen.where = append(it.gen.where, p.parseWhere(it.def)...)
			if p.eat(";") {
				it.shape = hir.VariantUnit
			} else {
				it.shape = hir.VariantStruct
				it.fields = p.parseStructFields(it.def)
			}
		}
		if it.shape != hir.VariantStruct {
			kind := base.CtorFn
			if it.shape == hir.VariantUnit {
				kind = base.CtorConst
			}
			it.ctor = p.tcx.CreateDef(it.def, ty.DefPathData{Kind: ty.DPCtor}, middle.DefData{Kind: base.DefCtor, CtorOf: base.CtorOfStruct, CtorKind: kind})
		}
	case "enum":
		it.kind = kw
		it.name = p.ident()
		it.def = p.def(parentDef, base.DefEnum, it.name, it.pos)
		it.gen = p.parseGenerics(it.def)
		it.gen.where = append(it.gen.where, p.parseWhere(it.def)...)
		p.expect("{")
		for !p.eat("}") {
			var vattrs []string
			for p.is("#") {
				vattrs = append(vattrs, p.attrText())
			}
			v := &aVariant{name: p.ident(), attrs: strings.Join(vattrs, "\n")}
			v.def = p.def(it.def, base.DefVariant, v.name, p.tok().pos)
			switch {
			case p.is("("):
				v.shape = hir.VariantTuple
				v.fields = p.parseTupleFields(v.def)
			case p.is("{"):
				v.shape = hir.VariantStruct
				v.fields = p.parseStructFields(v.def)
			default:
				v.shape = hir.VariantUnit
			}
			if v.shape != hir.VariantStruct {
				kind := base.CtorFn
				if v.shape == hir.VariantUnit {
					kind = base.CtorConst
				}
				v.ctor = p.tcx.CreateDef(v.def, ty.DefPathData{Kind: ty.DPCtor}, middle.DefData{Kind: base.DefCtor, CtorOf: base.CtorOfVariant, CtorKind: kind})
			}
			if p.eat("=") {
				v.disc = p.parseAnonConst(v.def)
			}
			it.variants = append(it.variants, v)
			p.eat(",")
		}
	case "trait":
		it.name = p.ident()
		if p.is("=") || (p.is("<") && p.traitAliasAhead()) {
			it.kind = "traitalias"
			it.def = p.def(parentDef, base.DefTraitAlias, it.name, it.pos)
			it.gen = p.parseGenerics(it.def)
			p.expect("=")
			it.bounds = p.parseBounds(it.def)
			it.gen.where = append(it.gen.where, p.parseWhere(it.def)...)
			p.expect(";")
			break
		}
		it.kind = "trait"
		it.def = p.def(parentDef, base.DefTrait, it.name, it.pos)
		it.gen = p.parseGenerics(it.def)
		if p.eat(":") {
			it.bounds = p.parseBounds(it.def)
		}
		it.gen.where = append(it.gen.where, p.parseWhere(it.def)...)
		p.expect("{")
		for !p.eat("}") {
			it.items = append(it.items, p.parseItem(it, it.def))
		}
	case "impl":
		it.kind = "impl"
		it.def = p.def(parentDef, base.DefImpl, "", it.pos)
		it.gen = p.parseGenerics(it.def)
		p.implHeader = it.gen
		neg := p.eat("!")
		t := p.parseTy(it.def)
		if p.eat("for") {
			if t.kind != "path" {
				p.fail("trait path expected")
			}
			path := t.path
			it.trait = &path
			it.negative = neg
			it.selfTy = p.parseTy(it.def)
			p.tcx.DefData(it.def).ImplOfTrait = true
		} else {
			it.selfTy = t
		}
		p.implHeader = nil
		it.gen.where = append(it.gen.where, p.parseWhere(it.def)...)
		p.expect("{")
		for !p.eat("}") {
			it.items = append(it.items, p.parseItem(it, it.def))
		}
	case "fn":
		it.kind = "fn"
		it.name = p.ident()
		k := base.DefFn
		if assoc {
			k = base.DefAssocFn
		}
		it.def = p.def(parentDef, k, it.name, it.pos)
		it.gen = p.parseGenerics(it.def)
		it.fn = p.parseFnDecl(it.def, it.gen)
		it.gen.where = append(it.gen.where, p.parseWhere(it.def)...)
		if it.isAsync {
			it.asyncDef = p.def(it.def, base.DefOpaqueTy, "", it.pos)
		}
		if p.eat(";") {
			it.hasBody = false
		} else {
			it.hasBody = true
			if it.isAsync {
				it.asyncBdy = p.def(it.def, base.DefClosure, "", it.pos)
			}
			it.body = p.parseBlockExpr(it.def)
		}
		_ = inExtern
	case "type":
		it.name = p.ident()
		switch {
		case inTrait:
			it.kind = "assocty"
			it.def = p.def(parentDef, base.DefAssocTy, it.name, it.pos)
			it.gen = p.parseGenerics(it.def)
			if p.eat(":") {
				it.bounds = p.parseBounds(it.def)
			}
			it.gen.where = append(it.gen.where, p.parseWhere(it.def)...)
			if p.eat("=") {
				it.ty = p.parseTy(it.def)
			}
		case inImpl:
			it.kind = "assocty"
			it.def = p.def(parentDef, base.DefAssocTy, it.name, it.pos)
			it.gen = p.parseGenerics(it.def)
			it.gen.where = append(it.gen.where, p.parseWhere(it.def)...)
			p.expect("=")
			it.ty = p.parseTy(it.def)
			p.assignOpaques(it.ty, it.def)
		case inExtern:
			it.kind = "foreignty"
			it.def = p.def(parentDef, base.DefForeignTy, it.name, it.pos)
			it.gen = &aGenerics{}
		default:
			it.kind = "tyalias"
			it.def = p.def(parentDef, base.DefTyAlias, it.name, it.pos)
			it.gen = p.parseGenerics(it.def)
			it.gen.where = append(it.gen.where, p.parseWhere(it.def)...)
			p.expect("=")
			it.ty = p.parseTy(it.def)
			p.assignOpaques(it.ty, it.def)
		}
		p.expect(";")
	case "const", "static":
		it.kind = kw
		if kw == "static" && p.eat("mut") {
			it.mut = true
		}
		it.name = p.ident()
		k := base.DefConst
		switch {
		case assoc:
			k = base.DefAssocConst
		case kw == "static":
			k = base.DefStatic
		}
		it.def = p.def(parentDef, k, it.name, it.pos)
		p.tcx.DefData(it.def).StaticMut = it.mut
		it.gen = p.parseGenerics(it.def)
		p.expect(":")
		it.ty = p.parseTy(it.def)
		if p.eat("=") {
			it.value = p.parseExpr(it.def)
			it.hasBody = true
		}
		p.expect(";")
	case "extern":
		it.kind = "extern"
		it.abi = "C"
		if p.tok().kind == 's' {
			it.abi = strings.Trim(p.next().text, `"`)
		}
		it.def = p.def(parentDef, base.DefForeignMod, "", it.pos)
		p.expect("{")
		for !p.eat("}") {
			it.items = append(it.items, p.parseItem(it, it.def))
		}
	default:
		p.p--
		p.fail("unknown item keyword %q", kw)
	}
	if it.gen != nil {
		it.gen.earlyBound(it.fn)
	}
	p.attrs[it.def] = attrsParse(p.t, it.attrs)
	for _, a := range p.attrs[it.def] {
		if a.HasName("lang") {
			v, _ := a.ValueStr()
			l, ok := middle.LangItemFromName(v)
			if !ok {
				p.t.Fatalf("unknown lang item %q", v)
			}
			p.lang.Set(l, it.def)
		}
	}
	p.all = append(p.all, it)
	p.byDef[it.def] = it
	switch {
	case inTrait:
		p.items.TraitItems = append(p.items.TraitItems, it.def)
	case inImpl:
		p.items.ImplItems = append(p.items.ImplItems, it.def)
	case inExtern:
		p.items.ForeignItems = append(p.items.ForeignItems, it.def)
	default:
		p.items.FreeItems = append(p.items.FreeItems, it.def)
		if it.name != "" {
			switch it.kind {
			case "fn", "const", "static":
				p.valueNS[it.name] = it.def
			default:
				p.typeNS[it.name] = it.def
				if it.ctor.IsValid() {
					p.valueNS[it.name] = it.ctor
				}
			}
		}
	}
	if inExtern && it.name != "" {
		if it.kind == "foreignty" {
			p.typeNS[it.name] = it.def
		} else {
			p.valueNS[it.name] = it.def
		}
	}
	return it
}

// traitAliasAhead reports whether `trait A<..> = ..` follows.
func (p *rsProg) traitAliasAhead() bool {
	depth := 0
	for i := p.p; ; i++ {
		switch p.toks[i].text {
		case "<":
			depth++
		case ">":
			depth--
			if depth == 0 {
				return p.toks[i+1].text == "="
			}
		case "{", ";", "":
			return false
		}
	}
}

func (p *rsProg) parseTupleFields(parent base.DefId) []*aField {
	p.expect("(")
	var out []*aField
	for i := 0; !p.eat(")"); i++ {
		p.eat("pub")
		f := &aField{name: fmt.Sprint(i)}
		f.def = p.def(parent, base.DefField, f.name, p.tok().pos)
		f.ty = p.parseTy(f.def)
		out = append(out, f)
		p.eat(",")
	}
	return out
}

func (p *rsProg) parseStructFields(parent base.DefId) []*aField {
	p.expect("{")
	var out []*aField
	for !p.eat("}") {
		p.eat("pub")
		f := &aField{name: p.ident()}
		f.def = p.def(parent, base.DefField, f.name, p.tok().pos)
		p.expect(":")
		f.ty = p.parseTy(f.def)
		if p.eat("=") {
			f.dflt = p.parseAnonConst(f.def)
		}
		out = append(out, f)
		p.eat(",")
	}
	return out
}

func (p *rsProg) parseGenerics(owner base.DefId) *aGenerics {
	g := &aGenerics{bounded: map[string]bool{}}
	p.curGen = g
	if !p.eat("<") {
		return g
	}
	for !p.eatGt() {
		gp := &aGenParam{pos: p.tok().pos}
		switch {
		case p.tok().kind == 'l':
			gp.lifetime = true
			name := p.next().text
			g.lts = append(g.lts, name)
			if p.eat(":") {
				g.bounded[name] = true
				for p.tok().kind == 'l' || p.is("+") {
					if t := p.next(); t.kind == 'l' {
						g.bounded[t.text] = true
					}
				}
			}
		case p.eat("const"):
			gp.isConst = true
			gp.name = p.ident()
			gp.def = p.def(owner, base.DefConstParam, gp.name, gp.pos)
			p.expect(":")
			gp.ty = p.parseTy(owner)
			if p.eat("=") {
				gp.ctDef = p.parseConstArgExpr(owner)
			}
		default:
			gp.name = p.ident()
			gp.def = p.def(owner, base.DefTyParam, gp.name, gp.pos)
			if p.eat(":") {
				saved := p.ltSink
				p.ltSink = g.bounded
				before := p.ltCount
				gp.bounds = p.parseBounds(owner)
				gp.hasLt = p.ltCount > before
				p.ltSink = saved
			}
			if p.eat("=") {
				gp.tyDef = p.parseTy(owner)
			}
		}
		if !gp.lifetime {
			g.params = append(g.params, gp)
		}
		p.eat(",")
	}
	return g
}

// parseWhere parses a where clause of item owner (the owner of anonymous
// constants in its types).
func (p *rsProg) parseWhere(owner base.DefId) []aWhere {
	var out []aWhere
	if !p.eat("where") {
		return nil
	}
	saved := p.ltSink
	if p.curGen != nil {
		p.ltSink = p.curGen.bounded
	}
	defer func() { p.ltSink = saved }()
	for !p.is("{") && !p.is(";") && !p.is("=") && !p.eof() {
		if p.tok().kind == 'l' {
			p.lifetime()
			p.expect(":")
			for p.tok().kind == 'l' || p.is("+") {
				if p.tok().kind == 'l' {
					p.lifetime()
				} else {
					p.next()
				}
			}
			p.eat(",")
			continue
		}
		w := aWhere{pos: p.tok().pos}
		if p.eat("for") {
			p.skipBinder()
		}
		w.ty = p.parseTy(owner)
		p.expect(":")
		before := p.ltCount
		w.bounds = p.parseBounds(owner)
		w.hasLt = p.ltCount > before
		out = append(out, w)
		p.eat(",")
	}
	return out
}

func (p *rsProg) skipBinder() {
	p.expect("<")
	for !p.eatGt() {
		p.next()
	}
}

// parseBounds parses `A + ?B + 'a + for<'x> C<..>` (lifetimes skipped).
func (p *rsProg) parseBounds(owner base.DefId) []aBound {
	var out []aBound
	for {
		switch {
		case p.tok().kind == 'l':
			p.lifetime()
		case p.is("(") || p.is("?") || p.is("!") || p.is("for") || p.is("const") || p.is("[") || p.tok().kind == 'i' || p.is("::"):
			paren := p.eat("(")
			b := aBound{polarity: hir.BoundPositive, pos: p.tok().pos}
			if p.eat("for") {
				p.skipBinder()
			}
			if p.eat("[") {
				p.expect("const")
				p.expect("]")
			}
			p.eat("const")
			switch {
			case p.eat("?"):
				b.polarity = hir.BoundMaybe
			case p.eat("!"):
				b.polarity = hir.BoundNegative
			}
			b.path = p.parsePath(owner, false)
			if paren {
				p.expect(")")
			}
			out = append(out, b)
		default:
			return out
		}
		if !p.eat("+") {
			return out
		}
	}
}

// parsePath parses a path with generic args; inExpr requires `::<`.
func (p *rsProg) parsePath(owner base.DefId, inExpr bool) aPath {
	path := aPath{pos: p.tok().pos}
	if p.eat("::") {
		path.segs = append(path.segs, aSeg{name: hir.PathRootName})
	}
	for {
		seg := aSeg{name: p.ident(), pos: p.toks[p.p-1].pos}
		if inExpr {
			if p.is("::") && p.peekN(1).text == "<" {
				p.next()
				seg.args = p.parseGenericArgs(owner)
			}
		} else if p.is("<") {
			seg.args = p.parseGenericArgs(owner)
		} else if p.is("(") && unicode.IsUpper(rune(seg.name[0])) {
			seg.args = p.parseParenArgs(owner)
		}
		path.segs = append(path.segs, seg)
		if p.is("::") && p.peekN(1).kind == 'i' {
			p.next()
			continue
		}
		return path
	}
}

func (p *rsProg) parseParenArgs(owner base.DefId) *aArgs {
	a := &aArgs{paren: true}
	p.expect("(")
	for !p.eat(")") {
		a.inputs = append(a.inputs, p.parseTy(owner))
		p.eat(",")
	}
	if p.eat("->") {
		a.output = p.parseTyNoBounds(owner)
	}
	return a
}

func (p *rsProg) parseGenericArgs(owner base.DefId) *aArgs {
	a := &aArgs{}
	p.expect("<")
	for !p.eatGt() {
		switch {
		case p.tok().kind == 'l':
			a.hasLt = true
			p.lifetime()
		case p.tok().kind == 'i' && (p.peekN(1).text == "=" || (p.peekN(1).text == ":" && p.peekN(2).text != ":")) || (p.tok().kind == 'i' && p.peekN(1).text == "<" && p.constraintAhead()):
			c := aConstraint{name: p.ident()}
			if p.is("<") {
				c.args = p.parseGenericArgs(owner)
			}
			if p.eat("=") {
				if p.is("{") || p.tok().kind == 'n' || p.is("-") {
					c.eqCt = p.parseConstArgExpr(owner)
				} else {
					c.eqTy = p.parseTy(owner)
				}
			} else {
				p.expect(":")
				c.bounds = p.parseBounds(owner)
			}
			a.constraints = append(a.constraints, c)
		case p.is("_"):
			p.next()
			a.args = append(a.args, aGenArg{inf: true})
		case p.is("{") || p.tok().kind == 'n' || p.tok().kind == 'c' || p.is("-") || p.is("true") || p.is("false"):
			a.args = append(a.args, aGenArg{ct: p.parseConstArgExpr(owner)})
		default:
			a.args = append(a.args, aGenArg{ty: p.parseTy(owner)})
		}
		p.eat(",")
	}
	return a
}

// constraintAhead reports whether `Name<..> =`/`:` (a GAT constraint)
// follows.
func (p *rsProg) constraintAhead() bool {
	depth := 0
	for i := p.p + 1; ; i++ {
		switch p.toks[i].text {
		case "<":
			depth++
		case ">":
			depth--
			if depth == 0 {
				n := p.toks[i+1].text
				return n == "=" || n == ":"
			}
		case "":
			return false
		}
	}
}

func (p *rsProg) parseTyNoBounds(owner base.DefId) *aTy { return p.parseTyX(owner, false) }
func (p *rsProg) parseTy(owner base.DefId) *aTy         { return p.parseTyX(owner, true) }

func (p *rsProg) parseTyX(owner base.DefId, allowPlus bool) *aTy {
	t := p.parseTyInner(owner, allowPlus)
	if t.end == 0 {
		t.end = p.toks[p.p-1].pos + len(p.toks[p.p-1].text)
	}
	return t
}

func (p *rsProg) parseTyInner(owner base.DefId, allowPlus bool) *aTy {
	t := &aTy{pos: p.tok().pos}
	switch {
	case p.eat("&"), p.is("&&"):
		if p.is("&&") {
			p.toks[p.p] = rtok{'p', "&", p.tok().pos + 1}
		}
		if p.tok().kind == 'l' {
			p.lifetime()
		} else if p.implHeader != nil {
			p.implHeader.early++
		}
		t.kind = "ref"
		t.mut = p.eat("mut")
		t.elem = p.parseTyNoBounds(owner)
	case p.eat("*"):
		t.kind = "ptr"
		if !p.eat("const") {
			p.expect("mut")
			t.mut = true
		}
		t.elem = p.parseTyNoBounds(owner)
	case p.eat("["):
		t.elem = p.parseTy(owner)
		if p.eat(";") {
			t.kind = "array"
			t.length = p.parseConstArgExpr(owner)
		} else {
			t.kind = "slice"
		}
		p.expect("]")
	case p.eat("("):
		t.kind = "tuple"
		single := false
		for !p.eat(")") {
			t.elems = append(t.elems, p.parseTy(owner))
			single = !p.eat(",")
		}
		if single && len(t.elems) == 1 {
			return t.elems[0]
		}
	case p.eat("!"):
		t.kind = "never"
	case p.eat("_"):
		t.kind = "infer"
	case p.is("fn") || p.is("unsafe") || p.is("extern") || p.is("for"):
		if p.eat("for") {
			p.skipBinder()
		}
		t.kind = "fn"
		t.unsafe = p.eat("unsafe")
		t.abi = "Rust"
		if p.eat("extern") {
			t.abi = "C"
			if p.tok().kind == 's' {
				t.abi = strings.Trim(p.next().text, `"`)
			}
		}
		p.expect("fn")
		t.fn = p.parseFnDecl(base.NoDef, nil)
	case p.eat("dyn"):
		t.kind = "dyn"
		t.bounds = p.parseBounds(owner)
	case p.eat("impl"):
		t.kind = "impl"
		t.bounds = p.parseBounds(owner)
	case p.eat("<"):
		t.kind = "qpath"
		t.qself = p.parseTy(owner)
		p.expect("as")
		trait := p.parsePath(owner, false)
		p.expect(">")
		for p.eat("::") {
			trait.segs = append(trait.segs, aSeg{name: p.ident()})
			if p.is("<") {
				trait.segs[len(trait.segs)-1].args = p.parseGenericArgs(owner)
			}
		}
		t.path = trait
	default:
		t.kind = "path"
		t.path = p.parsePath(owner, false)
		if allowPlus && p.is("+") {
			p.fail("ambiguous `+` in type")
		}
	}
	return t
}

func (p *rsProg) parseFnDecl(def base.DefId, g *aGenerics) *aFnDecl {
	d := &aFnDecl{inputs: map[string]bool{}, output: map[string]bool{}}
	saved := p.ltSink
	defer func() { p.ltSink = saved }()
	p.ltSink = d.inputs
	p.expect("(")
	for !p.eat(")") {
		var prm aParam
		switch {
		case p.is("&") && p.selfAhead():
			p.next()
			if p.tok().kind == 'l' {
				p.lifetime()
			}
			if p.eat("mut") {
				prm.self = "&mut self"
			} else {
				prm.self = "&self"
			}
			p.expect("self")
		case p.is("self") || (p.is("mut") && p.peekN(1).text == "self"):
			p.eat("mut")
			p.next()
			prm.self = "self"
			if p.eat(":") {
				prm.self = ""
				prm.name = "self"
				prm.ty = p.parseTy(def)
			}
		case p.is("..."):
			p.next()
			d.variadic = true
		default:
			if (p.tok().kind == 'i' || p.is("_")) && p.peekN(1).text == ":" {
				prm.name = p.next().text
				p.next()
			} else if p.is("mut") {
				p.next()
				prm.name = p.ident()
				p.expect(":")
			}
			prm.ty = p.parseTy(def)
			if g != nil {
				p.assignSynth(prm.ty, def, g)
			}
		}
		if !d.variadic {
			d.params = append(d.params, prm)
		}
		p.eat(",")
	}
	if p.eat("->") {
		p.ltSink = d.output
		d.ret = p.parseTy(def)
		p.assignOpaques(d.ret, def)
	}
	return d
}

// assignSynth turns every `impl Trait` in an argument type into a
// synthetic generic parameter of the fn (not inside fn pointer types).
func (p *rsProg) assignSynth(t *aTy, def base.DefId, g *aGenerics) {
	if t == nil {
		return
	}
	switch t.kind {
	case "impl":
		name := p.src[t.pos:t.end]
		gp := &aGenParam{name: name, synth: true, bounds: t.bounds, pos: t.pos}
		gp.def = p.def(def, base.DefTyParam, name, t.pos)
		g.params = append(g.params, gp)
		t.def = gp.def
	case "ref", "ptr", "slice", "array":
		p.assignSynth(t.elem, def, g)
	case "tuple":
		for _, e := range t.elems {
			p.assignSynth(e, def, g)
		}
	case "path":
		for _, sg := range t.path.segs {
			if sg.args != nil && !sg.args.paren {
				for _, a := range sg.args.args {
					p.assignSynth(a.ty, def, g)
				}
			}
		}
	}
}

// selfAhead reports whether `&self`, `&mut self`, `&'a self` or
// `&'a mut self` follows.
func (p *rsProg) selfAhead() bool {
	i := 1
	if p.peekN(i).kind == 'l' {
		i++
	}
	if p.peekN(i).text == "mut" {
		i++
	}
	return p.peekN(i).text == "self"
}

// assignOpaques allocates the DefIds of `impl Trait` in a return type.
func (p *rsProg) assignOpaques(t *aTy, parent base.DefId) {
	if t == nil || !parent.IsValid() {
		return
	}
	switch t.kind {
	case "impl":
		t.def = p.def(parent, base.DefOpaqueTy, "", t.pos)
		for _, b := range t.bounds {
			p.assignOpaquesPath(&b.path, t.def)
		}
	case "ref", "ptr", "slice", "array":
		p.assignOpaques(t.elem, parent)
	case "tuple":
		for _, e := range t.elems {
			p.assignOpaques(e, parent)
		}
	case "path":
		p.assignOpaquesPath(&t.path, parent)
	}
}

func (p *rsProg) assignOpaquesPath(path *aPath, parent base.DefId) {
	for _, s := range path.segs {
		if s.args == nil {
			continue
		}
		for _, a := range s.args.args {
			p.assignOpaques(a.ty, parent)
		}
		for _, c := range s.args.constraints {
			p.assignOpaques(c.eqTy, parent)
		}
		p.assignOpaques(s.args.output, parent)
	}
}

func (p *rsProg) boundsText(bs []aBound) string {
	var parts []string
	for _, b := range bs {
		parts = append(parts, b.path.segs[len(b.path.segs)-1].name)
	}
	return strings.Join(parts, " + ")
}

// ---- expressions ----

func (p *rsProg) parseAnonConst(parent base.DefId) *aExpr {
	pos := p.tok().pos
	e := &aExpr{kind: "anon", pos: pos}
	e.def = p.def(parent, base.DefAnonConst, "", pos)
	e.inner = p.parseExpr(e.def)
	return e
}

// parseConstArgExpr parses a const generic argument: a literal, a path, or
// a block (anon const unless it is a bare const parameter path).
func (p *rsProg) parseConstArgExpr(owner base.DefId) *aExpr {
	pos := p.tok().pos
	if p.tok().kind == 'i' && p.tok().text != "true" && p.tok().text != "false" && binOpPrec(p.peekN(1).text) == 0 {
		return &aExpr{kind: "path", path: p.parsePath(owner, true), pos: pos}
	}
	if p.is("{") && p.peekN(1).kind == 'i' && p.peekN(2).text == "}" && p.peekN(1).text != "true" && p.peekN(1).text != "false" {
		p.next()
		e := &aExpr{kind: "path", path: p.parsePath(owner, true), pos: pos}
		p.expect("}")
		return e
	}
	e := &aExpr{kind: "anon", pos: pos}
	if owner.IsValid() {
		e.def = p.def(owner, base.DefAnonConst, "", pos)
	}
	e.inner = p.parseExpr(e.def)
	return e
}

func (p *rsProg) parseBlockExpr(owner base.DefId) *aExpr {
	pos := p.tok().pos
	p.expect("{")
	e := &aExpr{kind: "block", pos: pos}
	for !p.eat("}") {
		if p.is("struct") || p.is("fn") || p.is("enum") || p.is("trait") || p.is("impl") || p.is("type") {
			it := p.parseItem(nil, owner)
			e.args = append(e.args, &aExpr{kind: "item", def: it.def, pos: it.pos})
			continue
		}
		if p.eat("let") {
			st := &aExpr{kind: "let", pos: p.tok().pos, lit: p.ident()}
			p.expect("=")
			st.inner = p.parseExpr(owner)
			p.expect(";")
			e.args = append(e.args, st)
			continue
		}
		x := p.parseExpr(owner)
		if p.eat(";") {
			e.args = append(e.args, &aExpr{kind: "semi", inner: x, pos: x.pos})
			continue
		}
		e.inner = x
		p.expect("}")
		break
	}
	if e.inner == nil && len(e.args) == 0 {
		return &aExpr{kind: "unit", pos: pos}
	}
	return e
}

// binOpPrec returns the precedence of the binary operators the front end
// supports (`* /` above `+ -`), 0 for anything else.
func binOpPrec(op string) int {
	switch op {
	case "*", "/":
		return 2
	case "+", "-":
		return 1
	}
	return 0
}

// parseExpr parses an expression with left-associative binary operators.
func (p *rsProg) parseExpr(owner base.DefId) *aExpr {
	return p.parseBinary(owner, p.parseUnaryExpr(owner), 1)
}

func (p *rsProg) parseBinary(owner base.DefId, lhs *aExpr, minPrec int) *aExpr {
	for {
		op := p.tok().text
		prec := binOpPrec(op)
		if p.tok().kind != 'p' || prec < minPrec {
			return lhs
		}
		p.next()
		rhs := p.parseUnaryExpr(owner)
		for binOpPrec(p.tok().text) > prec && p.tok().kind == 'p' {
			rhs = p.parseBinary(owner, rhs, prec+1)
		}
		lhs = &aExpr{kind: "binary", lit: op, args: []*aExpr{lhs, rhs}, pos: lhs.pos}
	}
}

func (p *rsProg) parseUnaryExpr(owner base.DefId) *aExpr {
	if p.is("#") {
		var attrs []string
		for p.is("#") {
			attrs = append(attrs, p.attrText())
		}
		e := p.parseExpr(owner)
		if !e.def.IsValid() {
			p.fail("attributes on an expression without a definition")
		}
		p.attrs[e.def] = attrsParse(p.t, strings.Join(attrs, "\n"))
		p.exprDefs = append(p.exprDefs, e.def)
		return e
	}
	pos := p.tok().pos
	t := p.tok()
	switch {
	case t.kind == 'n' || t.kind == 'c' || t.text == "true" || t.text == "false":
		p.next()
		return &aExpr{kind: "lit", lit: t.text, pos: pos}
	case p.eat("-"):
		return &aExpr{kind: "neg", inner: p.parseUnaryExpr(owner), pos: pos}
	case p.is("{"):
		return p.parseBlockExpr(owner)
	case p.is("(") && p.peekN(1).text == ")":
		p.next()
		p.next()
		return &aExpr{kind: "unit", pos: pos}
	case p.is("(") || p.is("["):
		kind, closer := "tuple", ")"
		if p.next().text == "[" {
			kind, closer = "array", "]"
		}
		e := &aExpr{kind: kind, pos: pos}
		for !p.eat(closer) {
			e.args = append(e.args, p.parseExpr(owner))
			p.eat(",")
		}
		return e
	case p.is("const") && p.peekN(1).text == "{":
		p.next()
		e := &aExpr{kind: "const", pos: pos}
		e.def = p.def(owner, base.DefInlineConst, "", pos)
		e.inner = p.parseBlockExpr(e.def)
		return e
	case p.is("async") && (p.peekN(1).text == "{" || p.peekN(1).text == "move"):
		p.next()
		p.eat("move")
		e := &aExpr{kind: "async", pos: pos}
		e.def = p.def(owner, base.DefClosure, "", pos)
		e.inner = p.parseBlockExpr(e.def)
		return e
	case p.is("|") || p.is("||") || p.is("move"):
		p.eat("move")
		e := &aExpr{kind: "closure", pos: pos}
		e.def = p.def(owner, base.DefClosure, "", pos)
		if !p.eat("||") {
			p.expect("|")
			for !p.eat("|") {
				prm := aParam{name: p.ident()}
				if p.eat(":") {
					prm.ty = p.parseTyNoBounds(e.def)
				}
				e.params = append(e.params, prm)
				p.eat(",")
			}
		}
		if p.eat("->") {
			e.ret = p.parseTyNoBounds(e.def)
		}
		e.inner = p.parseExpr(e.def)
		return e
	case t.kind == 'i':
		e := &aExpr{kind: "path", path: p.parsePath(owner, true), pos: pos}
		if p.eat("(") {
			call := &aExpr{kind: "call", inner: e, pos: pos}
			for !p.eat(")") {
				call.args = append(call.args, p.parseExpr(owner))
				p.eat(",")
			}
			return call
		}
		return e
	}
	p.fail("unsupported expression")
	return nil
}
