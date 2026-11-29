package traits

// A small Rust-like declaration language for trait-solver tests. A world
// is built from item declarations (structs, enums, traits, impls, fns)
// written in Rust syntax; the test registers fake providers for the
// middle queries the solver uses (generics_of, predicates_of, type_of,
// impl_trait_header, trait_impls_of, associated items, lang items, ...).
// Lifetimes are accepted and ignored. Function bodies are not supported:
// fn declarations end with `;` and serve as fn-item types and param envs.

import (
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"unicode"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/infer"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// ---- lexer ----

type tok struct {
	kind byte // 'i' ident, 'n' number, 's' string, 'p' punct, 0 EOF
	text string
}

func lex(src string) []tok {
	var out []tok
	i := 0
	for i < len(src) {
		c := src[i]
		switch {
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case unicode.IsSpace(rune(c)):
			i++
		case c == '\'':
			j := i + 1
			for j < len(src) && (isIdentChar(src[j])) {
				j++
			}
			i = j // lifetimes are dropped
		case isIdentStart(c):
			j := i
			for j < len(src) && isIdentChar(src[j]) {
				j++
			}
			out = append(out, tok{'i', src[i:j]})
			i = j
		case c >= '0' && c <= '9':
			j := i
			for j < len(src) && (src[j] >= '0' && src[j] <= '9' || src[j] == '_') {
				j++
			}
			out = append(out, tok{'n', strings.ReplaceAll(src[i:j], "_", "")})
			i = j
		case c == '"':
			j := i + 1
			for src[j] != '"' {
				j++
			}
			out = append(out, tok{'s', src[i+1 : j]})
			i = j + 1
		default:
			for _, p := range []string{"::", "->", "=>"} {
				if strings.HasPrefix(src[i:], p) {
					out = append(out, tok{'p', p})
					i += len(p)
					goto next
				}
			}
			out = append(out, tok{'p', string(c)})
			i++
		next:
		}
	}
	return out
}

func isIdentStart(c byte) bool { return c == '_' || unicode.IsLetter(rune(c)) }
func isIdentChar(c byte) bool  { return isIdentStart(c) || c >= '0' && c <= '9' }

type parser struct {
	toks []tok
	pos  int
}

func (p *parser) peek() tok {
	if p.pos < len(p.toks) {
		return p.toks[p.pos]
	}
	return tok{}
}

func (p *parser) peekN(n int) tok {
	if p.pos+n < len(p.toks) {
		return p.toks[p.pos+n]
	}
	return tok{}
}

func (p *parser) next() tok { t := p.peek(); p.pos++; return t }

func (p *parser) is(s string) bool { t := p.peek(); return t.kind != 0 && t.text == s && t.kind != 's' }

func (p *parser) eat(s string) bool {
	if p.is(s) {
		p.pos++
		return true
	}
	return false
}

func (p *parser) expect(s string) {
	if !p.eat(s) {
		panic(fmt.Sprintf("dsl: expected %q, found %q at token %d", s, p.peek().text, p.pos))
	}
}

func (p *parser) ident() string {
	t := p.next()
	if t.kind != 'i' {
		panic(fmt.Sprintf("dsl: expected identifier, found %q", t.text))
	}
	return t.text
}

// ---- syntax ----

type texpr struct {
	kind     string // path ref ptr array slice tuple fnptr dyn qpath never infer intvar floatvar
	path     *pathExpr
	mut      bool
	elem     *texpr
	elems    []*texpr
	lenExpr  *garg
	ret      *texpr
	unsafe   bool
	abi      string
	bounds   []boundExpr
	qself    *texpr
	assoc    string
	inferIdx int
}

type garg struct {
	ty  *texpr
	num string
	// name is a const parameter or const item name (as an argument).
	name string
}

type binding struct {
	name string
	ty   *texpr
}

type pathExpr struct {
	name     string
	args     []garg
	bindings []binding
}

type boundExpr struct {
	maybe bool // ?Sized
	neg   bool // !Trait
	path  pathExpr
}

type genericParam struct {
	name    string
	isConst bool
	constTy *texpr
	bounds  []boundExpr
	def     *texpr
}

type wherePred struct {
	ty     *texpr
	bounds []boundExpr
}

type assocDecl struct {
	isFn      bool
	name      string
	generics  []genericParam
	bounds    []boundExpr
	value     *texpr
	where     []wherePred
	isDefault bool
	fnParams  []*texpr
	fnRet     *texpr
}

type itemDecl struct {
	kind      string // struct enum union trait impl fn
	attrs     map[string]string
	name      string
	generics  []genericParam
	where     []wherePred
	supers    []boundExpr
	auto      bool
	unsafe    bool
	isDefault bool
	negative  bool
	traitPath *pathExpr
	selfTy    *texpr
	fields    [][]fieldDecl // per variant
	variants  []string
	tupleLike []bool
	assocs    []assocDecl
	fnParams  []*texpr
	fnRet     *texpr
	prelude   bool
}

type fieldDecl struct {
	name   string
	ty     *texpr
	unsafe bool
}

func (p *parser) parseItems() []*itemDecl {
	var out []*itemDecl
	for p.peek().kind != 0 {
		out = append(out, p.parseItem())
	}
	return out
}

func (p *parser) parseAttrs() map[string]string {
	attrs := map[string]string{}
	for p.is("#") {
		p.next()
		p.expect("[")
		name := p.ident()
		val := ""
		if p.eat("=") {
			val = p.next().text
		} else if p.eat("(") {
			depth := 1
			for depth > 0 {
				t := p.next()
				if t.text == "(" {
					depth++
				} else if t.text == ")" {
					depth--
				} else {
					val += t.text
				}
			}
		}
		p.expect("]")
		attrs[name] = val
	}
	return attrs
}

func (p *parser) parseItem() *itemDecl {
	it := &itemDecl{attrs: p.parseAttrs()}
	p.eat("pub")
	for {
		switch {
		case p.eat("auto"):
			it.auto = true
			continue
		case p.eat("unsafe"):
			it.unsafe = true
			continue
		case p.eat("default"):
			it.isDefault = true
			continue
		case p.eat("const") && p.is("trait"):
			continue
		}
		break
	}
	kw := p.ident()
	it.kind = kw
	switch kw {
	case "struct", "union":
		it.name = p.ident()
		it.generics = p.parseGenerics()
		switch {
		case p.eat(";"):
			it.fields = [][]fieldDecl{nil}
			it.tupleLike = []bool{true}
		case p.is("("):
			it.fields = [][]fieldDecl{p.parseTupleFields()}
			it.tupleLike = []bool{true}
			it.where = p.parseWhere()
			p.expect(";")
		default:
			it.where = p.parseWhere()
			it.fields = [][]fieldDecl{p.parseNamedFields()}
			it.tupleLike = []bool{false}
		}
		it.variants = []string{it.name}
	case "enum":
		it.name = p.ident()
		it.generics = p.parseGenerics()
		it.where = p.parseWhere()
		p.expect("{")
		for !p.eat("}") {
			p.parseAttrs()
			v := p.ident()
			it.variants = append(it.variants, v)
			switch {
			case p.is("("):
				it.fields = append(it.fields, p.parseTupleFields())
				it.tupleLike = append(it.tupleLike, true)
			case p.is("{"):
				it.fields = append(it.fields, p.parseNamedFields())
				it.tupleLike = append(it.tupleLike, false)
			default:
				it.fields = append(it.fields, nil)
				it.tupleLike = append(it.tupleLike, true)
			}
			if p.eat("=") {
				p.next()
			}
			p.eat(",")
		}
	case "trait":
		it.name = p.ident()
		it.generics = p.parseGenerics()
		if p.eat(":") {
			it.supers = p.parseBounds()
		}
		it.where = p.parseWhere()
		p.expect("{")
		for !p.eat("}") {
			it.assocs = append(it.assocs, p.parseAssoc())
		}
	case "impl":
		it.generics = p.parseGenerics()
		neg := p.eat("!")
		first := p.parseType()
		if p.eat("for") {
			it.negative = neg
			it.traitPath = first.path
			it.selfTy = p.parseType()
		} else {
			it.selfTy = first
		}
		it.where = p.parseWhere()
		if !p.eat(";") {
			p.expect("{")
			for !p.eat("}") {
				it.assocs = append(it.assocs, p.parseAssoc())
			}
		}
	case "fn":
		it.name = p.ident()
		it.generics = p.parseGenerics()
		it.fnParams, it.fnRet = p.parseFnSig()
		it.where = p.parseWhere()
		p.expect(";")
	default:
		panic("dsl: unknown item " + kw)
	}
	return it
}

func (p *parser) parseFnSig() ([]*texpr, *texpr) {
	var params []*texpr
	p.expect("(")
	for !p.eat(")") {
		if p.peek().kind == 'i' && p.peekN(1).text == ":" {
			p.next()
			p.next()
		}
		params = append(params, p.parseType())
		p.eat(",")
	}
	var ret *texpr
	if p.eat("->") {
		ret = p.parseType()
	}
	return params, ret
}

func (p *parser) parseAssoc() assocDecl {
	p.parseAttrs()
	var a assocDecl
	if p.eat("default") {
		a.isDefault = true
	}
	switch {
	case p.eat("type"):
		a.name = p.ident()
		a.generics = p.parseGenerics()
		if p.eat(":") {
			a.bounds = p.parseBounds()
		}
		a.where = p.parseWhere()
		if p.eat("=") {
			a.value = p.parseType()
		}
		a.where = append(a.where, p.parseWhere()...)
		p.expect(";")
	case p.eat("fn"):
		a.isFn = true
		a.name = p.ident()
		a.generics = p.parseGenerics()
		a.fnParams, a.fnRet = p.parseFnSig()
		a.where = p.parseWhere()
		p.expect(";")
	default:
		panic("dsl: unknown associated item " + p.peek().text)
	}
	return a
}

func (p *parser) parseTupleFields() []fieldDecl {
	var fs []fieldDecl
	p.expect("(")
	for !p.eat(")") {
		p.eat("pub")
		fs = append(fs, fieldDecl{name: strconv.Itoa(len(fs)), ty: p.parseType()})
		p.eat(",")
	}
	return fs
}

func (p *parser) parseNamedFields() []fieldDecl {
	var fs []fieldDecl
	p.expect("{")
	for !p.eat("}") {
		p.eat("pub")
		uns := p.eat("unsafe")
		n := p.ident()
		p.expect(":")
		fs = append(fs, fieldDecl{name: n, ty: p.parseType(), unsafe: uns})
		p.eat(",")
	}
	return fs
}

func (p *parser) parseGenerics() []genericParam {
	var gs []genericParam
	if !p.eat("<") {
		return nil
	}
	for !p.eat(">") {
		if p.peek().kind == 0 {
			panic("dsl: unterminated generics")
		}
		if p.eat("const") {
			n := p.ident()
			p.expect(":")
			gs = append(gs, genericParam{name: n, isConst: true, constTy: p.parseType()})
		} else if p.peek().kind == 'i' {
			g := genericParam{name: p.ident()}
			if p.eat(":") {
				g.bounds = p.parseBounds()
			}
			if p.eat("=") {
				g.def = p.parseType()
			}
			gs = append(gs, g)
		} else if p.eat(":") {
			// lifetime bounds `'a: 'b` (lifetime dropped)
			p.next()
		}
		p.eat(",")
	}
	return gs
}

func (p *parser) parseWhere() []wherePred {
	if !p.eat("where") {
		return nil
	}
	var ws []wherePred
	for !p.is("{") && !p.is(";") && !p.is("=") && p.peek().kind != 0 {
		if p.eat(",") {
			continue
		}
		t := p.parseType()
		p.expect(":")
		ws = append(ws, wherePred{ty: t, bounds: p.parseBounds()})
	}
	return ws
}

func (p *parser) parseBounds() []boundExpr {
	var bs []boundExpr
	for {
		if p.is(",") || p.is(">") || p.is("{") || p.is(";") || p.is("=") || p.is("where") || p.peek().kind == 0 {
			return bs
		}
		if p.peek().kind != 'i' && !p.is("?") && !p.is("!") && !p.is("~") && !p.is("[") {
			// lifetime bound (already dropped) or `+`
			if p.eat("+") {
				continue
			}
			return bs
		}
		b := boundExpr{}
		if p.eat("?") {
			b.maybe = true
		}
		if p.eat("!") {
			b.neg = true
		}
		if p.eat("[") {
			p.expect("const")
			p.expect("]")
		}
		p.eat("const")
		b.path = p.parsePath()
		bs = append(bs, b)
		if !p.eat("+") {
			return bs
		}
	}
}

func (p *parser) parsePath() pathExpr {
	pe := pathExpr{name: p.ident()}
	for p.is("::") && p.peekN(1).kind == 'i' {
		p.next()
		pe.name += "::" + p.ident()
	}
	if p.eat("<") {
		for !p.eat(">") {
			if p.peek().kind == 'i' && p.peekN(1).text == "=" {
				n := p.ident()
				p.next()
				pe.bindings = append(pe.bindings, binding{name: n, ty: p.parseType()})
			} else if p.peek().kind == 'n' {
				pe.args = append(pe.args, garg{num: p.next().text})
			} else if p.is("{") {
				p.next()
				g := garg{}
				if p.peek().kind == 'n' {
					g.num = p.next().text
				} else {
					g.name = p.ident()
				}
				p.expect("}")
				pe.args = append(pe.args, g)
			} else {
				pe.args = append(pe.args, garg{ty: p.parseType()})
			}
			p.eat(",")
		}
	} else if p.is("(") && (pe.name == "Fn" || pe.name == "FnMut" || pe.name == "FnOnce" || strings.HasPrefix(pe.name, "AsyncFn")) {
		var ins []*texpr
		p.next()
		for !p.eat(")") {
			ins = append(ins, p.parseType())
			p.eat(",")
		}
		pe.args = []garg{{ty: &texpr{kind: "tuple", elems: ins}}}
		if p.eat("->") {
			pe.bindings = append(pe.bindings, binding{name: "Output", ty: p.parseType()})
		} else if !strings.HasPrefix(pe.name, "AsyncFn") {
			pe.bindings = append(pe.bindings, binding{name: "Output", ty: &texpr{kind: "tuple"}})
		}
	}
	return pe
}

func (p *parser) parseType() *texpr {
	switch {
	case p.eat("&"):
		p.eat("&")
		m := p.eat("mut")
		return &texpr{kind: "ref", mut: m, elem: p.parseType()}
	case p.eat("*"):
		m := p.eat("mut")
		if !m {
			p.expect("const")
		}
		return &texpr{kind: "ptr", mut: m, elem: p.parseType()}
	case p.eat("["):
		el := p.parseType()
		if p.eat(";") {
			g := garg{}
			if p.peek().kind == 'n' {
				g.num = p.next().text
			} else {
				p.eat("{")
				g.name = p.ident()
				p.eat("}")
			}
			p.expect("]")
			return &texpr{kind: "array", elem: el, lenExpr: &g}
		}
		p.expect("]")
		return &texpr{kind: "slice", elem: el}
	case p.eat("("):
		var es []*texpr
		trailingComma := false
		for !p.eat(")") {
			es = append(es, p.parseType())
			trailingComma = p.eat(",")
		}
		if len(es) == 1 && !trailingComma {
			return es[0]
		}
		return &texpr{kind: "tuple", elems: es}
	case p.eat("!"):
		return &texpr{kind: "never"}
	case p.eat("?"):
		t := p.next()
		switch t.text {
		case "int":
			return &texpr{kind: "intvar"}
		case "float":
			return &texpr{kind: "floatvar"}
		}
		n, _ := strconv.Atoi(t.text)
		return &texpr{kind: "infer", inferIdx: n}
	case p.eat("<"):
		self := p.parseType()
		p.expect("as")
		tr := p.parsePath()
		p.expect(">")
		p.expect("::")
		name := p.ident()
		e := &texpr{kind: "qpath", qself: self, path: &tr, assoc: name}
		if p.is("<") {
			sub := p.parsePathArgsOnly()
			e.elems = sub
		}
		return e
	case p.is("dyn"):
		p.next()
		return &texpr{kind: "dyn", bounds: p.parseBounds()}
	case p.is("unsafe") || p.is("extern") || p.is("fn"):
		e := &texpr{kind: "fnptr"}
		if p.eat("unsafe") {
			e.unsafe = true
		}
		if p.eat("extern") {
			e.abi = "C"
			if p.peek().kind == 's' {
				e.abi = p.next().text
			}
		}
		p.expect("fn")
		e.elems, e.ret = p.parseFnSig()
		return e
	}
	pe := p.parsePath()
	return &texpr{kind: "path", path: &pe}
}

func (p *parser) parsePathArgsOnly() []*texpr {
	var out []*texpr
	p.expect("<")
	for !p.eat(">") {
		out = append(out, p.parseType())
		p.eat(",")
	}
	return out
}

// ---- world ----

type defInfo struct {
	decl     *itemDecl
	assoc    *assocDecl
	kind     base.DefKind
	params   map[string]ty.GenericArg
	ownScope []genericParam
}

type world struct {
	t     testing.TB
	tcx   *middle.Ctxt
	root  base.DefId
	names map[string]base.DefId
	info  map[base.DefId]*defInfo

	generics      map[base.DefId]*ty.Generics
	preds         map[base.DefId]*ty.GenericPredicates
	superPreds    map[base.DefId][]ty.SpannedPredicate
	impliedPreds  map[base.DefId][]ty.SpannedPredicate
	itemBounds    map[base.DefId][]*ty.Predicate
	typeOf        map[base.DefId]*ty.Ty
	adts          map[base.DefId]*ty.AdtDef
	traitDefs     map[base.DefId]*ty.TraitDef
	implHeaders   map[base.DefId]*ty.ImplTraitHeader
	assocList     map[base.DefId][]*ty.AssocItem
	assocItem     map[base.DefId]*ty.AssocItem
	defaultness   map[base.DefId]ty.Defaultness
	fnSigs        map[base.DefId]*ty.FnSig
	lang          *middle.LangItems
	traitImpls    map[base.DefId]*ty.TraitImpls
	dynIncompat   map[base.DefId]bool
	implOrder     []base.DefId
	coroutines    map[base.DefId]ty.CoroutineKind
	nclosures     int
	coroutineFor  map[base.DefId]base.DefId
	cur           *inferScope
	curTrait      base.DefId
	npreludeImpls int
	namedTys      map[string]*ty.Ty
	features      []string
	coreRoot      base.DefId
	downRoot      base.DefId
	lastImplArgs  ty.GenericArgs
	saved         map[base.DefId][]*ty.Ty
}

var worldCounter atomic.Int32

var registerOnce = func() bool { Register(); return true }()

// newWorld builds a world from declarations (the prelude first).
func newWorld(t testing.TB, src string) *world {
	// Every world gets its own crate number: types are interned process-wide
	// and must not be shared between worlds running in parallel.
	// The prelude lives in its own crate (standing for core) before the
	// local crate of the declarations, so coherence sees core's items as
	// remote.
	// A downstream crate (items marked `#[crate = "down"]`) follows the
	// local crate; it sees the local crate and core, the local crate sees
	// core (design §5.1.2 crate views).
	krate := base.CrateNum(worldCounter.Add(3)) - 1
	g := &session.Graph{}
	for i := base.CrateNum(0); i <= krate+1; i++ {
		g.Crates = append(g.Crates, &session.Crate{Num: i, Name: "t"})
	}
	tcx := middle.New(&session.Session{Graph: g})
	w := &world{
		t: t, tcx: tcx, names: map[string]base.DefId{}, info: map[base.DefId]*defInfo{},
		generics: map[base.DefId]*ty.Generics{}, preds: map[base.DefId]*ty.GenericPredicates{},
		superPreds: map[base.DefId][]ty.SpannedPredicate{}, impliedPreds: map[base.DefId][]ty.SpannedPredicate{},
		itemBounds: map[base.DefId][]*ty.Predicate{}, typeOf: map[base.DefId]*ty.Ty{},
		adts: map[base.DefId]*ty.AdtDef{}, traitDefs: map[base.DefId]*ty.TraitDef{},
		implHeaders: map[base.DefId]*ty.ImplTraitHeader{}, assocList: map[base.DefId][]*ty.AssocItem{},
		assocItem: map[base.DefId]*ty.AssocItem{}, defaultness: map[base.DefId]ty.Defaultness{},
		fnSigs: map[base.DefId]*ty.FnSig{}, lang: middle.NewLangItems(), traitImpls: map[base.DefId]*ty.TraitImpls{},
		dynIncompat: map[base.DefId]bool{}, coroutines: map[base.DefId]ty.CoroutineKind{},
		coroutineFor: map[base.DefId]base.DefId{}, namedTys: map[string]*ty.Ty{}, saved: map[base.DefId][]*ty.Ty{},
	}
	w.coreRoot = tcx.CreateCrateRoot(krate-1, base.Span{})
	w.downRoot = tcx.CreateCrateRoot(krate+1, base.Span{})
	w.root = tcx.CreateCrateRoot(krate, base.Span{})
	w.curTrait = base.NoDef
	w.installProviders()
	pre := (&parser{toks: lex(dslPrelude)}).parseItems()
	for _, it := range pre {
		it.prelude = true
	}
	items := append(pre, (&parser{toks: lex(src)}).parseItems()...)
	for _, it := range items {
		if d, ok := it.attrs["derive"]; ok {
			for _, tr := range strings.Split(d, ",") {
				items = append(items, &itemDecl{kind: "impl", attrs: map[string]string{}, traitPath: &pathExpr{name: tr},
					selfTy: &texpr{kind: "path", path: &pathExpr{name: it.name}}})
			}
		}
	}
	for _, it := range items {
		w.declare(it)
	}
	for _, it := range items {
		w.lowerGenerics(it)
	}
	for _, it := range items {
		w.lowerItem(it)
	}
	return w
}

func (w *world) declare(it *itemDecl) {
	var kind base.DefKind
	data := ty.DefPathData{Kind: ty.DPTypeNs, Name: it.name}
	switch it.kind {
	case "struct":
		kind = base.DefStruct
	case "enum":
		kind = base.DefEnum
	case "union":
		kind = base.DefUnion
	case "trait":
		kind = base.DefTrait
	case "impl":
		kind = base.DefImpl
		data = ty.DefPathData{Kind: ty.DPImpl}
	case "fn":
		kind = base.DefFn
		data = ty.DefPathData{Kind: ty.DPValueNs, Name: it.name}
	}
	parent := w.root
	if it.prelude {
		parent = w.coreRoot
	} else if it.attrs["crate"] == "down" {
		parent = w.downRoot
	}
	def := w.tcx.CreateDef(parent, data, middle.DefData{Kind: kind, ImplOfTrait: it.traitPath != nil})
	w.info[def] = &defInfo{decl: it, kind: kind}
	if it.kind == "impl" {
		if it.prelude {
			w.npreludeImpls++
			it.name = fmt.Sprintf("prelude_impl#%d", w.npreludeImpls-1)
		} else {
			w.implOrder = append(w.implOrder, def)
			it.name = fmt.Sprintf("impl#%d", len(w.implOrder)-1)
		}
	}
	w.names[it.name] = def
	if l, ok := it.attrs["lang"]; ok {
		li, ok := middle.LangItemFromName(l)
		if !ok {
			panic("dsl: unknown lang item " + l)
		}
		w.lang.Set(li, def)
	}
	for i := range it.assocs {
		a := &it.assocs[i]
		k := base.DefAssocTy
		dk := ty.DPTypeNs
		if a.isFn {
			k, dk = base.DefAssocFn, ty.DPValueNs
		}
		ad := w.tcx.CreateDef(def, ty.DefPathData{Kind: dk, Name: a.name}, middle.DefData{Kind: k})
		w.info[ad] = &defInfo{decl: it, assoc: a, kind: k}
		w.names[it.name+"::"+a.name] = ad
		if it.kind == "trait" {
			if l, ok := langOfAssoc[it.attrs["lang"]+"::"+a.name]; ok {
				w.lang.Set(l, ad)
			}
		}
	}
}

// langOfAssoc names the lang items of associated types of lang traits.
var langOfAssoc = map[string]middle.LangItem{
	"fn_once::Output":                 middle.LangItemFnOnceOutput,
	"future_trait::Output":            middle.LangItemFutureOutput,
	"discriminant_kind::Discriminant": middle.LangItemDiscriminant,
	"pointee_trait::Metadata":         middle.LangItemMetadata,
	"coroutine::Yield":                middle.LangItemCoroutineYield,
	"coroutine::Return":               middle.LangItemCoroutineReturn,
	"async_fn_once::Output":           middle.LangItemAsyncFnOnceOutput,
	"async_fn_once::CallOnceFuture":   middle.LangItemCallOnceFuture,
	"async_fn_mut::CallRefFuture":     middle.LangItemCallRefFuture,
	"async_fn_kind_helper::Upvars":    middle.LangItemAsyncFnKindUpvars,
}

func (w *world) lowerGenerics(it *itemDecl) {
	def := w.names[it.name]
	var own []ty.GenericParamDef
	hasSelf := it.kind == "trait"
	if hasSelf {
		own = append(own, ty.GenericParamDef{Name: "Self", Def: def, Index: 0, Kind: ty.TypeParamKind})
	}
	own = append(own, w.paramDefs(def, len(own), it.generics)...)
	w.generics[def] = ty.NewGenerics(base.NoDef, 0, own, hasSelf)
	scope := map[string]ty.GenericArg{}
	for i := range own {
		scope[own[i].Name] = own[i].ToArg()
	}
	w.info[def].params = scope
	for i := range it.assocs {
		a := &it.assocs[i]
		ad := w.names[it.name+"::"+a.name]
		parent := w.generics[def]
		ownA := w.paramDefs(ad, parent.Count(), a.generics)
		w.generics[ad] = ty.NewGenerics(def, parent.Count(), ownA, hasSelf)
		s2 := map[string]ty.GenericArg{}
		for k, v := range scope {
			s2[k] = v
		}
		for i := range ownA {
			s2[ownA[i].Name] = ownA[i].ToArg()
		}
		w.info[ad].params = s2
	}
}

func (w *world) paramDefs(owner base.DefId, start int, gs []genericParam) []ty.GenericParamDef {
	var out []ty.GenericParamDef
	for i, g := range gs {
		k := ty.TypeParamKind
		if g.isConst {
			k = ty.ConstParamKind
		}
		pd := w.tcx.CreateDef(owner, ty.DefPathData{Kind: ty.DPTypeNs, Name: g.name}, middle.DefData{Kind: base.DefTyParam})
		out = append(out, ty.GenericParamDef{Name: g.name, Def: pd, Index: uint32(start + i), Kind: k, HasDefault: g.def != nil})
	}
	return out
}

func (w *world) adtTy(def base.DefId, args ty.GenericArgs) *ty.Ty {
	return ty.NewAdt(w.adts[def], args)
}

func (w *world) lowerItem(it *itemDecl) {
	def := w.names[it.name]
	sc := w.info[def].params
	switch it.kind {
	case "struct", "enum", "union":
		w.preds[def] = &ty.GenericPredicates{Parent: base.NoDef, Predicates: w.paramPreds(sc, it.generics, it.where)}
	case "trait":
		w.curTrait = def
		defer func() { w.curTrait = base.NoDef }()
		td := &ty.TraitDef{Def: def, HasAutoImpl: it.auto, IsCoinductive: it.auto, IsMarker: hasAttr(it, "marker"),
			ParenSugar: hasAttr(it, "rustc_paren_sugar"), IsFundamental: hasAttr(it, "fundamental")}
		if it.unsafe {
			td.Safety = ty.Unsafe
		}
		if hasAttr(it, "rustc_coinductive") || it.attrs["lang"] == "sized" || it.attrs["lang"] == "meta_sized" {
			td.IsCoinductive = true
		}
		w.traitDefs[def] = td
		if hasAttr(it, "dyn_incompatible") || hasAttr(it, "rustc_dyn_incompatible_trait") {
			w.dynIncompat[def] = true
		}
		self := ty.Types.SelfParam
		var supers []ty.SpannedPredicate
		for _, b := range it.supers {
			for _, p := range w.lowerBound(sc, self, b) {
				supers = append(supers, ty.SpannedPredicate{Pred: p})
			}
		}
		w.superPreds[def] = supers
		where := w.paramPreds(sc, it.generics, it.where)
		implied := append([]ty.SpannedPredicate(nil), supers...)
		for _, sp := range where {
			if st := predSelfTy(sp.Pred); st == self || (st != nil && st.Kind() == ty.Alias && st.AliasKind() == ty.Projection && st.Alias().SelfTy() == self) {
				implied = append(implied, sp)
			}
		}
		w.impliedPreds[def] = implied
		all := []ty.SpannedPredicate{{Pred: ty.IdentityTraitRef(w.tcx, def).ToPredicate()}}
		all = append(all, supers...)
		all = append(all, where...)
		w.preds[def] = &ty.GenericPredicates{Parent: base.NoDef, Predicates: all}
		var items []*ty.AssocItem
		for i := range it.assocs {
			a := &it.assocs[i]
			ad := w.names[it.name+"::"+a.name]
			asc := w.info[ad].params
			ai := &ty.AssocItem{Def: ad, Name: a.name, Container: ty.ContainerTrait}
			if a.isFn {
				ai.Kind = ty.AssocFn
				w.defaultness[ad] = ty.Defaultness{Default: true}
				w.fnSigs[ad] = w.lowerFnSig(asc, a.fnParams, a.fnRet)
			} else {
				ai.Kind = ty.AssocType
				w.defaultness[ad] = ty.Defaultness{Default: true, HasValue: a.value != nil}
				alias := ty.NewProjection(ad, ty.IdentityArgs(w.tcx, ad))
				var bounds []*ty.Predicate
				maybe := false
				for _, b := range a.bounds {
					if b.maybe {
						maybe = true
					}
					bounds = append(bounds, w.lowerBound(asc, alias, b)...)
				}
				if !maybe {
					bounds = append([]*ty.Predicate{w.sizedPred(alias)}, bounds...)
				}
				w.itemBounds[ad] = bounds
				if a.value != nil {
					w.typeOf[ad] = w.lowerTy(asc, a.value)
				}
			}
			w.preds[ad] = &ty.GenericPredicates{Parent: def, Predicates: w.paramPreds(asc, a.generics, a.where)}
			items = append(items, ai)
			w.assocItem[ad] = ai
		}
		w.assocList[def] = items
	case "impl":
		w.preds[def] = &ty.GenericPredicates{Parent: base.NoDef, Predicates: w.paramPreds(sc, it.generics, it.where)}
		selfTy := w.lowerTy(sc, it.selfTy)
		w.typeOf[def] = selfTy
		if it.isDefault {
			w.defaultness[def] = ty.Defaultness{Default: true}
		}
		if it.traitPath == nil {
			return
		}
		trait := w.lookup(it.traitPath.name)
		tr := w.lowerTraitRef(sc, selfTy, *it.traitPath, trait)
		h := &ty.ImplTraitHeader{TraitRef: tr}
		if it.negative {
			h.Polarity = ty.ImplNegative
		}
		w.implHeaders[def] = h
		ti := w.traitImpls[trait]
		if ti == nil {
			ti = &ty.TraitImpls{}
			w.traitImpls[trait] = ti
		}
		st, ok := ty.SimplifyType(selfTy, ty.TreatParamsInstantiateWithInfer)
		ti.Add(def, st, ok)
		var items []*ty.AssocItem
		for i := range it.assocs {
			a := &it.assocs[i]
			ad := w.names[it.name+"::"+a.name]
			asc := w.info[ad].params
			ti := w.names[w.declName(trait)+"::"+a.name]
			ai := &ty.AssocItem{Def: ad, Name: a.name, Container: ty.ContainerTraitImpl, TraitItem: ti}
			if a.isFn {
				ai.Kind = ty.AssocFn
				w.fnSigs[ad] = w.lowerFnSig(asc, a.fnParams, a.fnRet)
			} else {
				ai.Kind = ty.AssocType
				w.typeOf[ad] = w.lowerTy(asc, a.value)
			}
			if a.isDefault {
				w.defaultness[ad] = ty.Defaultness{Default: true, HasValue: true}
			}
			w.preds[ad] = &ty.GenericPredicates{Parent: def, Predicates: w.paramPreds(asc, a.generics, a.where)}
			items = append(items, ai)
			w.assocItem[ad] = ai
		}
		w.assocList[def] = items
	case "fn":
		w.preds[def] = &ty.GenericPredicates{Parent: base.NoDef, Predicates: w.paramPreds(sc, it.generics, it.where)}
		w.fnSigs[def] = w.lowerFnSig(sc, it.fnParams, it.fnRet)
	}
	if it.kind == "struct" || it.kind == "enum" || it.kind == "union" {
		w.lowerAdt(def, it)
	}
}

func (w *world) declName(def base.DefId) string { return w.info[def].decl.name }

func hasAttr(it *itemDecl, n string) bool { _, ok := it.attrs[n]; return ok }

func predSelfTy(p *ty.Predicate) *ty.Ty {
	switch p.Kind() {
	case ty.PredTrait:
		return p.Trait().SelfTy()
	case ty.PredProjection:
		return p.Projection().SelfTy()
	}
	return nil
}

func (w *world) lowerAdt(def base.DefId, it *itemDecl) {
	sc := w.info[def].params
	kind := map[string]ty.AdtKind{"struct": ty.AdtStruct, "enum": ty.AdtEnum, "union": ty.AdtUnion}[it.kind]
	defer func() { w.typeOf[def] = w.adtTy(def, ty.IdentityArgs(w.tcx, def)) }()
	var vs []ty.VariantDef
	for vi, fs := range it.fields {
		vd := def
		if kind == ty.AdtEnum {
			vd = w.tcx.CreateDef(def, ty.DefPathData{Kind: ty.DPTypeNs, Name: it.variants[vi]}, middle.DefData{Kind: base.DefVariant})
		}
		v := ty.VariantDef{Def: vd, Name: it.variants[vi], HasCtor: it.tupleLike[vi], Discr: ty.VariantDiscr{Kind: ty.DiscrRelative, Offset: uint32(vi)}}
		for _, f := range fs {
			fd := w.tcx.CreateDef(vd, ty.DefPathData{Kind: ty.DPValueNs, Name: f.name}, middle.DefData{Kind: base.DefField})
			fdef := ty.FieldDef{Did: fd, Name: f.name, Vis: ty.VisPublic}
			if f.unsafe {
				fdef.Safety = ty.Unsafe
			}
			v.Fields = append(v.Fields, fdef)
			w.info[fd] = &defInfo{kind: base.DefField, params: sc}
			defer func(fd base.DefId, t *texpr) { w.typeOf[fd] = w.lowerTy(sc, t) }(fd, f.ty)
		}
		vs = append(vs, v)
	}
	var flags ty.AdtFlags
	if hasAttr(it, "fundamental") {
		flags |= ty.AdtIsFundamental
	}
	switch it.attrs["lang"] {
	case "phantom_data":
		flags |= ty.AdtIsPhantomData
	case "owned_box":
		flags |= ty.AdtIsBox
	case "manually_drop":
		flags |= ty.AdtIsManuallyDrop
	}
	w.adts[def] = ty.NewAdtDef(def, kind, vs, ty.ReprOptions{}, flags)
}

func (w *world) sizedPred(t *ty.Ty) *ty.Predicate {
	return ty.NewTraitRef(w.langItem(middle.LangItemSized), ty.TypeArg(t)).ToPredicate()
}

func (w *world) lookup(name string) base.DefId {
	d, ok := w.names[name]
	if !ok {
		panic("dsl: unknown name " + name)
	}
	return d
}

func (w *world) paramPreds(sc map[string]ty.GenericArg, gs []genericParam, where []wherePred) []ty.SpannedPredicate {
	var out []ty.SpannedPredicate
	add := func(p *ty.Predicate) { out = append(out, ty.SpannedPredicate{Pred: p}) }
	for _, g := range gs {
		a := sc[g.name]
		if g.isConst {
			add(ty.NewConstArgHasType(a.Const(), w.lowerTy(sc, g.constTy)))
			continue
		}
		maybe := false
		for _, b := range g.bounds {
			if b.maybe {
				maybe = true
			}
		}
		if !maybe {
			add(w.sizedPred(a.Ty()))
		} else if ms, ok := w.lang.Get(middle.LangItemMetaSized); ok {
			add(ty.NewTraitRef(ms, a).ToPredicate())
		}
		for _, b := range g.bounds {
			for _, p := range w.lowerBound(sc, a.Ty(), b) {
				add(p)
			}
		}
	}
	for _, wp := range where {
		self := w.lowerTy(sc, wp.ty)
		for _, b := range wp.bounds {
			for _, p := range w.lowerBound(sc, self, b) {
				add(p)
			}
		}
	}
	return out
}

func (w *world) lowerBound(sc map[string]ty.GenericArg, self *ty.Ty, b boundExpr) []*ty.Predicate {
	if b.maybe {
		return nil
	}
	trait := w.lookup(b.path.name)
	tr := w.lowerTraitRef(sc, self, b.path, trait)
	pol := ty.Positive
	if b.neg {
		pol = ty.Negative
	}
	out := []*ty.Predicate{ty.NewTraitPredicate(ty.TraitPredicate{TraitRef: tr, Polarity: pol})}
	for _, bd := range b.path.bindings {
		ad, args := w.findAssoc(tr, bd.name)
		alias := ty.AliasTerm{Kind: ty.ProjectionTy, Def: ad, Args: args}
		out = append(out, ty.NewProjectionPredicate(ty.ProjectionPredicate{Alias: alias, Term: ty.TypeTerm(w.lowerTy(sc, bd.ty))}))
	}
	return out
}

func (w *world) lowerTraitRef(sc map[string]ty.GenericArg, self *ty.Ty, pe pathExpr, trait base.DefId) ty.TraitRef {
	args := []ty.GenericArg{ty.TypeArg(self)}
	for _, a := range pe.args {
		args = append(args, w.lowerArg(sc, a))
	}
	g := w.generics[trait]
	for len(args) < g.Count() {
		p := g.OwnParams[len(args)]
		d := w.info[trait].decl.generics[len(args)-1].def
		if d == nil {
			panic("dsl: missing argument for " + p.Name)
		}
		args = append(args, ty.Instantiate(ty.TypeArg(w.lowerTy(w.info[trait].params, d)), ty.NewArgs(args...)))
	}
	return ty.TraitRef{Def: trait, Args: ty.NewArgs(args...)}
}

func (w *world) lowerArg(sc map[string]ty.GenericArg, a garg) ty.GenericArg {
	switch {
	case a.num != "":
		n, _ := strconv.ParseUint(a.num, 10, 64)
		return ty.ConstArg(ty.NewUsizeConst(n))
	case a.name != "":
		return sc[a.name]
	}
	if a.ty.kind == "path" && len(a.ty.path.args) == 0 {
		if v, ok := sc[a.ty.path.name]; ok && v.Const() != nil {
			return v
		}
	}
	return ty.TypeArg(w.lowerTy(sc, a.ty))
}

var prims = map[string]*ty.Ty{
	"bool": ty.Types.Bool, "char": ty.Types.Char, "str": ty.Types.Str,
	"i8": ty.Types.I8, "i16": ty.Types.I16, "i32": ty.Types.I32, "i64": ty.Types.I64, "i128": ty.Types.I128, "isize": ty.Types.Isize,
	"u8": ty.Types.U8, "u16": ty.Types.U16, "u32": ty.Types.U32, "u64": ty.Types.U64, "u128": ty.Types.U128, "usize": ty.Types.Usize,
	"f32": ty.Types.F32, "f64": ty.Types.F64,
}

// inferScope maps `?N`, `?int`, `?float` to inference variables of a
// context while lowering query strings.
type inferScope struct {
	infcx *infer.InferCtxt
	vars  map[int]*ty.Ty
}

func (w *world) lowerTy(sc map[string]ty.GenericArg, e *texpr) *ty.Ty {
	switch e.kind {
	case "ref":
		m := ty.Immut
		if e.mut {
			m = ty.Mut
		}
		return ty.NewRef(w.lowerTy(sc, e.elem), m)
	case "ptr":
		m := ty.Immut
		if e.mut {
			m = ty.Mut
		}
		return ty.NewPtr(w.lowerTy(sc, e.elem), m)
	case "array":
		return ty.NewArray(w.lowerTy(sc, e.elem), w.lowerArg(sc, *e.lenExpr).Const())
	case "slice":
		return ty.NewSlice(w.lowerTy(sc, e.elem))
	case "tuple":
		var ts []*ty.Ty
		for _, x := range e.elems {
			ts = append(ts, w.lowerTy(sc, x))
		}
		return ty.NewTup(ts...)
	case "never":
		return ty.Types.Never
	case "infer":
		if v, ok := w.cur.vars[e.inferIdx]; ok {
			return v
		}
		v := w.cur.infcx.NextTyVar(base.Span{})
		w.cur.vars[e.inferIdx] = v
		return v
	case "intvar":
		return w.cur.infcx.NextIntVar()
	case "floatvar":
		return w.cur.infcx.NextFloatVar(base.Span{})
	case "fnptr":
		var ins []*ty.Ty
		for _, x := range e.elems {
			ins = append(ins, w.lowerTy(sc, x))
		}
		out := ty.Types.Unit
		if e.ret != nil {
			out = w.lowerTy(sc, e.ret)
		}
		s := ty.Safe
		if e.unsafe {
			s = ty.Unsafe
		}
		abi := ty.AbiRust
		if e.abi != "" {
			abi, _ = ty.ParseAbi(e.abi)
		}
		return ty.NewFnPtr(ty.NewFnSig(ins, out, false, s, abi))
	case "qpath":
		self := w.lowerTy(sc, e.qself)
		trait := w.lookup(e.path.name)
		tr := w.lowerTraitRef(sc, self, *e.path, trait)
		ad := w.lookup(w.declName(trait) + "::" + e.assoc)
		args := tr.Args
		for _, x := range e.elems {
			args = args.Append(ty.TypeArg(w.lowerTy(sc, x)))
		}
		return ty.NewProjection(ad, args)
	case "dyn":
		var eps []ty.ExistentialPredicate
		dummy := ty.Types.TraitObjectDummySelf
		for _, b := range e.bounds {
			trait := w.lookup(b.path.name)
			tr := w.lowerTraitRef(sc, dummy, b.path, trait)
			if w.traitDefs[trait].HasAutoImpl {
				eps = append(eps, ty.ExAutoTraitPred(trait))
				continue
			}
			eps = append(eps, ty.ExTraitPred(ty.ErasingSelf(tr)))
			for _, bd := range b.path.bindings {
				ad, args := w.findAssoc(tr, bd.name)
				pp := ty.ProjectionPredicate{Alias: ty.AliasTerm{Kind: ty.ProjectionTy, Def: ad, Args: args}, Term: ty.TypeTerm(w.lowerTy(sc, bd.ty))}
				eps = append(eps, ty.ExProjectionPred(ty.ProjectionErasingSelf(pp)))
			}
		}
		return ty.NewDynamic(ty.NewExistentialPredicates(eps...))
	}
	pe := e.path
	if t, ok := prims[pe.name]; ok {
		return t
	}
	if t, ok := w.namedTys[pe.name]; ok {
		return t
	}
	if strings.HasPrefix(pe.name, "Self::") && w.curTrait.IsValid() {
		ad := w.lookup(w.declName(w.curTrait) + "::" + strings.TrimPrefix(pe.name, "Self::"))
		return ty.NewProjection(ad, ty.IdentityArgs(w.tcx, w.curTrait))
	}
	if pe.name == "Self" {
		if v, ok := sc["Self"]; ok {
			return v.Ty()
		}
	}
	if v, ok := sc[pe.name]; ok {
		return v.Ty()
	}
	def := w.lookup(pe.name)
	switch w.info[def].kind {
	case base.DefStruct, base.DefEnum, base.DefUnion:
		var args []ty.GenericArg
		for _, a := range pe.args {
			args = append(args, w.lowerArg(sc, a))
		}
		decl := w.info[def].decl
		for len(args) < len(decl.generics) {
			d := decl.generics[len(args)].def
			if d == nil {
				panic("dsl: missing type argument for " + pe.name)
			}
			args = append(args, ty.Instantiate(ty.TypeArg(w.lowerTy(w.info[def].params, d)), ty.NewArgs(args...)))
		}
		if w.adts[def] == nil {
			w.lowerAdt(def, decl)
		}
		return ty.NewAdt(w.adts[def], ty.NewArgs(args...))
	case base.DefFn:
		var args []ty.GenericArg
		for _, a := range pe.args {
			args = append(args, w.lowerArg(sc, a))
		}
		return ty.NewFnDef(def, ty.NewArgs(args...))
	}
	panic("dsl: not a type: " + pe.name)
}

func (w *world) lowerFnSig(sc map[string]ty.GenericArg, params []*texpr, ret *texpr) *ty.FnSig {
	var ins []*ty.Ty
	for _, p := range params {
		ins = append(ins, w.lowerTy(sc, p))
	}
	out := ty.Types.Unit
	if ret != nil {
		out = w.lowerTy(sc, ret)
	}
	return ty.NewFnSig(ins, out, false, ty.Safe, ty.AbiRust)
}

func init() { _ = registerOnce }

// mustGet returns a lang item that the prelude defines.
func (w *world) langItem(l middle.LangItem) base.DefId {
	d, ok := w.lang.Get(l)
	if !ok {
		panic(fmt.Sprintf("dsl: lang item %v not declared", l))
	}
	return d
}

// findAssoc finds associated type name in tr's trait or a supertrait and
// returns it with the trait ref arguments it is projected from.
func (w *world) findAssoc(tr ty.TraitRef, name string) (base.DefId, ty.GenericArgs) {
	if d, ok := w.names[w.declName(tr.Def)+"::"+name]; ok {
		return d, tr.Args
	}
	for _, sp := range w.superPreds[tr.Def] {
		if st, ok := sp.Pred.AsTrait(); ok {
			if d, args, ok := w.tryFindAssoc(ty.Instantiate(st.TraitRef, tr.Args), name); ok {
				return d, args
			}
		}
	}
	panic("dsl: no associated type " + name)
}

func (w *world) tryFindAssoc(tr ty.TraitRef, name string) (d base.DefId, args ty.GenericArgs, ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	d, args = w.findAssoc(tr, name)
	return d, args, true
}
