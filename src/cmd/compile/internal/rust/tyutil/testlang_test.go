package tyutil

// A parser for the small subset of Rust item syntax the tests use to build
// fake worlds (traits, structs, enums, unions, impls, fns, mods). Bodies
// are skipped. The same sources are compiled by the real rustc to produce
// the expected outputs in testdata.

import (
	"fmt"
	"strings"
)

type rtok struct {
	kind byte // 'i' ident, 'p' punct, 'n' number, 's' string, 'l' lifetime, 0 EOF
	s    string
}

func lexRust(src string) []rtok {
	var out []rtok
	i := 0
	for i < len(src) {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case strings.HasPrefix(src[i:], "//"):
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			j := i
			for j < len(src) && (src[j] == '_' || src[j] >= 'a' && src[j] <= 'z' || src[j] >= 'A' && src[j] <= 'Z' || src[j] >= '0' && src[j] <= '9') {
				j++
			}
			out = append(out, rtok{'i', src[i:j]})
			i = j
		case c >= '0' && c <= '9':
			j := i
			for j < len(src) && (src[j] >= '0' && src[j] <= '9' || src[j] == '_' || src[j] >= 'a' && src[j] <= 'z') {
				j++
			}
			out = append(out, rtok{'n', src[i:j]})
			i = j
		case c == '"':
			j := i + 1
			for src[j] != '"' {
				j++
			}
			out = append(out, rtok{'s', src[i+1 : j]})
			i = j + 1
		case c == '\'' && i+2 < len(src) && src[i+2] != '\'':
			j := i + 1
			for j < len(src) && (src[j] == '_' || src[j] >= 'a' && src[j] <= 'z' || src[j] >= 'A' && src[j] <= 'Z' || src[j] >= '0' && src[j] <= '9') {
				j++
			}
			out = append(out, rtok{'l', src[i:j]})
			i = j
		default:
			p := string(c)
			for _, m := range []string{"::", "->", "=>", "..."} {
				if strings.HasPrefix(src[i:], m) {
					p = m
				}
			}
			out = append(out, rtok{'p', p})
			i += len(p)
		}
	}
	return out
}

// AST of the subset.

type rAttr struct {
	name  string
	value string   // `#[name = "value"]`
	args  []string // `#[name(a, b)]`
}

type rBound struct {
	maybe bool // `?Sized`
	path  *rPath
}

type rParam struct {
	name    string
	isConst bool
	constTy *rType
	bounds  []rBound
	def     *rType // default
}

type rBinding struct {
	name string
	ty   *rType
}

type rPath struct {
	name     string // last segment (earlier segments are ignored)
	args     []*rType
	bindings []rBinding
	// fnArgs/fnRet: parenthesized `Fn(A, B) -> R` sugar.
	paren  bool
	fnArgs []*rType
	fnRet  *rType
}

type rType struct {
	kind   string // path, ref, ptr, tuple, array, slice, dyn, never, fnptr, qpath, assoc
	mut    bool
	path   *rPath
	elems  []*rType
	n      string
	bounds []rBound
	// qpath: <self as trait>::assoc; assoc: base::assoc (base a path type)
	self  *rType
	trait *rPath
	assoc string
}

type rWhere struct {
	ty     *rType
	bounds []rBound
}

type rFn struct {
	name      string
	attrs     []rAttr
	generics  []rParam
	recv      string // "", "&self", "&mut self", "self", "typed"
	recvTy    *rType
	params    []*rType
	ret       *rType
	where     []rWhere
	hasBody   bool
	isDefault bool
	isFinal   bool
	isAsync   bool
	cvariadic bool
}

type rAssocTy struct {
	name      string
	generics  []rParam
	bounds    []rBound
	where     []rWhere
	def       *rType
	isDefault bool
}

type rConst struct {
	name     string
	ty       *rType
	hasValue bool
}

type rField struct {
	name string
	ty   *rType
	pub  bool
}

type rVariant struct {
	name   string
	fields []rField
	tuple  bool
}

type rItem struct {
	kind     string // trait, struct, enum, union, impl, fn, mod, alias
	name     string
	attrs    []rAttr
	generics []rParam
	where    []rWhere
	// trait
	supers []rBound
	fns    []rFn
	types  []rAssocTy
	consts []rConst
	isAuto bool
	unsafe bool
	// struct/union/enum
	fields   []rField
	variants []rVariant
	tuple    bool
	// impl
	negative  bool
	trait     *rPath
	self      *rType
	isDefault bool
	// fn
	fn *rFn
	// mod
	items []*rItem
	// alias
	aliased *rType
}

type rFile struct {
	features []string
	items    []*rItem
}

type rparser struct {
	toks []rtok
	pos  int
}

func (p *rparser) peek() rtok {
	if p.pos < len(p.toks) {
		return p.toks[p.pos]
	}
	return rtok{}
}

func (p *rparser) peekN(n int) rtok {
	if p.pos+n < len(p.toks) {
		return p.toks[p.pos+n]
	}
	return rtok{}
}

func (p *rparser) next() rtok { t := p.peek(); p.pos++; return t }

func (p *rparser) is(s string) bool {
	t := p.peek()
	return (t.kind == 'p' || t.kind == 'i') && t.s == s
}

func (p *rparser) eat(s string) bool {
	if p.is(s) {
		p.pos++
		return true
	}
	return false
}

func (p *rparser) expect(s string) {
	if !p.eat(s) {
		panic(fmt.Sprintf("testlang: expected %q, found %q at token %d", s, p.peek().s, p.pos))
	}
}

func (p *rparser) ident() string {
	t := p.next()
	if t.kind != 'i' {
		panic(fmt.Sprintf("testlang: expected identifier, found %q", t.s))
	}
	return t.s
}

// skipGroup skips a balanced (), [] or {} group starting at the opener.
func (p *rparser) skipGroup() {
	depth := 0
	for {
		t := p.next()
		if t.kind == 0 {
			panic("testlang: unbalanced group")
		}
		if t.kind == 'p' {
			switch t.s {
			case "(", "[", "{":
				depth++
			case ")", "]", "}":
				depth--
			}
		}
		if depth == 0 {
			return
		}
	}
}

func parseRust(src string) *rFile {
	p := &rparser{toks: lexRust(src)}
	f := &rFile{}
	for p.is("#") && p.peekN(1).s == "!" {
		p.next()
		p.next()
		p.expect("[")
		name := p.ident()
		if name == "feature" {
			p.expect("(")
			for !p.eat(")") {
				f.features = append(f.features, p.ident())
				p.eat(",")
			}
			p.expect("]")
		} else {
			p.pos--
			p.pos--
			p.skipGroup()
		}
	}
	f.items = p.items("")
	return f
}

func (p *rparser) items(end string) []*rItem {
	var out []*rItem
	for p.peek().kind != 0 && !p.is(end) {
		if it := p.item(); it != nil {
			out = append(out, it)
		}
	}
	return out
}

func (p *rparser) attrs() []rAttr {
	var out []rAttr
	for p.is("#") {
		p.next()
		p.expect("[")
		a := rAttr{name: p.ident()}
		if p.eat("=") {
			a.value = p.next().s
		} else if p.eat("(") {
			for !p.eat(")") {
				a.args = append(a.args, p.next().s)
				p.eat(",")
			}
		}
		p.expect("]")
		out = append(out, a)
	}
	return out
}

func (p *rparser) skipVis() bool {
	if p.eat("pub") {
		if p.is("(") {
			p.skipGroup()
		}
		return true
	}
	return false
}

func (p *rparser) item() *rItem {
	attrs := p.attrs()
	p.skipVis()
	it := &rItem{attrs: attrs}
	for {
		switch {
		case p.eat("unsafe"):
			it.unsafe = true
			continue
		case p.eat("auto"):
			it.isAuto = true
			continue
		case p.is("default") && p.peekN(1).s == "impl":
			p.next()
			it.isDefault = true
			continue
		}
		break
	}
	switch kw := p.ident(); kw {
	case "use", "extern", "static", "const":
		for !p.eat(";") {
			if p.is("{") {
				p.skipGroup()
			} else {
				p.next()
			}
		}
		return nil
	case "mod":
		it.kind = "mod"
		it.name = p.ident()
		p.expect("{")
		it.items = p.items("}")
		p.expect("}")
	case "type":
		it.kind = "alias"
		it.name = p.ident()
		it.generics = p.generics()
		p.expect("=")
		it.aliased = p.ty()
		p.expect(";")
	case "trait":
		it.kind = "trait"
		it.name = p.ident()
		it.generics = p.generics()
		if p.eat(":") {
			it.supers = p.bounds()
		}
		it.where = p.whereClause()
		p.traitBody(it)
	case "struct", "union":
		it.kind = kw
		it.name = p.ident()
		it.generics = p.generics()
		switch {
		case p.eat(";"):
		case p.is("("):
			it.tuple = true
			it.fields = p.tupleFields()
			it.where = p.whereClause()
			p.expect(";")
		default:
			it.where = p.whereClause()
			it.fields = p.namedFields()
		}
	case "enum":
		it.kind = "enum"
		it.name = p.ident()
		it.generics = p.generics()
		it.where = p.whereClause()
		p.expect("{")
		for !p.eat("}") {
			p.attrs()
			v := rVariant{name: p.ident()}
			switch {
			case p.is("("):
				v.tuple = true
				v.fields = p.tupleFields()
			case p.is("{"):
				v.fields = p.namedFields()
			}
			if p.eat("=") {
				p.next()
			}
			p.eat(",")
			it.variants = append(it.variants, v)
		}
	case "impl":
		it.kind = "impl"
		it.generics = p.generics()
		it.negative = p.eat("!")
		first := p.ty()
		if p.eat("for") {
			it.trait = first.path
			it.self = p.ty()
		} else {
			it.self = first
		}
		it.where = p.whereClause()
		p.traitBody(it)
	case "fn", "async":
		p.pos--
		it.kind = "fn"
		it.fn = p.fn(attrs)
		it.name = it.fn.name
	default:
		panic("testlang: unexpected item keyword " + kw)
	}
	return it
}

func (p *rparser) traitBody(it *rItem) {
	p.expect("{")
	for !p.eat("}") {
		attrs := p.attrs()
		p.skipVis()
		isDefault := p.eat("default")
		isFinal := p.eat("final")
		switch {
		case p.is("type"):
			p.next()
			at := rAssocTy{name: p.ident(), isDefault: isDefault}
			at.generics = p.generics()
			if p.eat(":") {
				at.bounds = p.bounds()
			}
			at.where = p.whereClause()
			if p.eat("=") {
				at.def = p.ty()
			}
			p.expect(";")
			it.types = append(it.types, at)
		case p.is("const"):
			p.next()
			c := rConst{name: p.ident()}
			p.expect(":")
			c.ty = p.ty()
			if p.eat("=") {
				c.hasValue = true
				for !p.is(";") {
					p.next()
				}
			}
			p.expect(";")
			it.consts = append(it.consts, c)
		default:
			f := p.fn(attrs)
			f.isDefault = isDefault
			f.isFinal = isFinal
			it.fns = append(it.fns, *f)
		}
	}
}

func (p *rparser) fn(attrs []rAttr) *rFn {
	f := &rFn{attrs: attrs}
	for {
		switch {
		case p.eat("async"):
			f.isAsync = true
			continue
		case p.eat("unsafe"), p.eat("const"):
			continue
		case p.eat("extern"):
			if p.peek().kind == 's' {
				p.next()
			}
			continue
		}
		break
	}
	p.expect("fn")
	f.name = p.ident()
	f.generics = p.generics()
	p.expect("(")
	first := true
	for !p.eat(")") {
		if first {
			first = false
			switch {
			case p.is("&") && (p.peekN(1).s == "self" || p.peekN(2).s == "self" && p.peekN(1).kind == 'l'):
				p.next()
				if p.peek().kind == 'l' {
					p.next()
				}
				p.next()
				f.recv = "&self"
				p.eat(",")
				continue
			case p.is("&") && (p.peekN(1).s == "mut" && p.peekN(2).s == "self" || p.peekN(1).kind == 'l' && p.peekN(2).s == "mut" && p.peekN(3).s == "self"):
				p.next()
				if p.peek().kind == 'l' {
					p.next()
				}
				p.next()
				p.next()
				f.recv = "&mut self"
				p.eat(",")
				continue
			case p.is("self") || p.is("mut") && p.peekN(1).s == "self":
				p.eat("mut")
				p.next()
				if p.eat(":") {
					f.recv = "typed"
					f.recvTy = p.ty()
				} else {
					f.recv = "self"
				}
				p.eat(",")
				continue
			}
		}
		if p.eat("...") {
			f.cvariadic = true
			p.eat(",")
			continue
		}
		// pattern: ident or _
		p.eat("mut")
		p.next()
		p.expect(":")
		f.params = append(f.params, p.ty())
		p.eat(",")
	}
	if p.eat("->") {
		f.ret = p.ty()
	}
	f.where = p.whereClause()
	if p.is("{") {
		f.hasBody = true
		p.skipGroup()
	} else {
		p.expect(";")
	}
	return f
}

func (p *rparser) generics() []rParam {
	var out []rParam
	if !p.eat("<") {
		return nil
	}
	for !p.eat(">") {
		if p.peek().kind == 'l' {
			p.next()
			if p.eat(":") {
				for p.peek().kind == 'l' || p.is("+") {
					p.next()
				}
			}
			p.eat(",")
			continue
		}
		var gp rParam
		if p.eat("const") {
			gp.isConst = true
			gp.name = p.ident()
			p.expect(":")
			gp.constTy = p.ty()
		} else {
			gp.name = p.ident()
			if p.eat(":") {
				gp.bounds = p.bounds()
			}
		}
		if p.eat("=") {
			gp.def = p.ty()
		}
		out = append(out, gp)
		p.eat(",")
	}
	return out
}

func (p *rparser) bounds() []rBound {
	var out []rBound
	for {
		switch {
		case p.peek().kind == 'l':
			p.next()
		case p.eat("?"):
			out = append(out, rBound{maybe: true, path: p.path()})
		case p.is("(") || p.is("{") || p.is(";") || p.is(",") || p.is(">") || p.is("where") || p.is("=") || p.is(")"):
			return out
		default:
			out = append(out, rBound{path: p.path()})
		}
		if !p.eat("+") {
			return out
		}
	}
}

func (p *rparser) whereClause() []rWhere {
	var out []rWhere
	if !p.eat("where") {
		return nil
	}
	for !p.is("{") && !p.is(";") {
		if p.peek().kind == 'l' {
			p.next()
			p.expect(":")
			for p.peek().kind == 'l' || p.is("+") {
				p.next()
			}
			p.eat(",")
			continue
		}
		w := rWhere{ty: p.ty()}
		p.expect(":")
		w.bounds = p.bounds()
		out = append(out, w)
		p.eat(",")
	}
	return out
}

func (p *rparser) path() *rPath {
	p.eat("::")
	name := p.ident()
	// Module prefixes are lowercase; `Self::X` and `T::X` are projections.
	for p.is("::") && p.peekN(1).kind == 'i' && name[0] >= 'a' && name[0] <= 'z' {
		p.next()
		name = p.ident()
	}
	pa := &rPath{name: name}
	if p.is("(") && (name == "Fn" || name == "FnMut" || name == "FnOnce" || name == "AsyncFn" || name == "AsyncFnMut" || name == "AsyncFnOnce") {
		pa.paren = true
		p.next()
		for !p.eat(")") {
			pa.fnArgs = append(pa.fnArgs, p.ty())
			p.eat(",")
		}
		if p.eat("->") {
			pa.fnRet = p.ty()
		}
		return pa
	}
	if p.eat("<") {
		for !p.eat(">") {
			if p.peek().kind == 'l' {
				p.next()
				p.eat(",")
				continue
			}
			if p.peek().kind == 'i' && p.peekN(1).s == "=" {
				b := rBinding{name: p.ident()}
				p.next()
				b.ty = p.ty()
				pa.bindings = append(pa.bindings, b)
			} else if p.peek().kind == 'n' {
				pa.args = append(pa.args, &rType{kind: "const", n: p.next().s})
			} else {
				pa.args = append(pa.args, p.ty())
			}
			p.eat(",")
		}
	}
	return pa
}

func (p *rparser) ty() *rType {
	switch {
	case p.eat("&"):
		if p.peek().kind == 'l' {
			p.next()
		}
		return &rType{kind: "ref", mut: p.eat("mut"), elems: []*rType{p.ty()}}
	case p.eat("*"):
		mut := p.eat("mut")
		if !mut {
			p.expect("const")
		}
		return &rType{kind: "ptr", mut: mut, elems: []*rType{p.ty()}}
	case p.eat("("):
		t := &rType{kind: "tuple"}
		for !p.eat(")") {
			t.elems = append(t.elems, p.ty())
			p.eat(",")
		}
		if len(t.elems) == 1 && p.toks[p.pos-2].s != "," {
			return t.elems[0]
		}
		return t
	case p.eat("["):
		e := p.ty()
		if p.eat(";") {
			n := p.next().s
			p.expect("]")
			return &rType{kind: "array", elems: []*rType{e}, n: n}
		}
		p.expect("]")
		return &rType{kind: "slice", elems: []*rType{e}}
	case p.eat("!"):
		return &rType{kind: "never"}
	case p.eat("dyn"):
		return &rType{kind: "dyn", bounds: p.bounds()}
	case p.eat("<"):
		self := p.ty()
		p.expect("as")
		tr := p.path()
		p.expect(">")
		p.expect("::")
		return &rType{kind: "qpath", self: self, trait: tr, assoc: p.ident()}
	case p.is("fn") || p.is("unsafe") || p.is("extern"):
		for !p.eat("fn") {
			p.next()
		}
		t := &rType{kind: "fnptr"}
		p.expect("(")
		for !p.eat(")") {
			if p.peek().kind == 'i' && p.peekN(1).s == ":" {
				p.next()
				p.next()
			}
			t.elems = append(t.elems, p.ty())
			p.eat(",")
		}
		if p.eat("->") {
			t.self = p.ty()
		}
		return t
	case p.eat("_"):
		return &rType{kind: "infer"}
	}
	pa := p.path()
	t := &rType{kind: "path", path: pa}
	if p.is("::") && p.peekN(1).kind == 'i' {
		p.next()
		return &rType{kind: "assoc", self: t, assoc: p.ident()}
	}
	return t
}

func (p *rparser) tupleFields() []rField {
	var out []rField
	p.expect("(")
	for !p.eat(")") {
		p.attrs()
		pub := p.skipVis()
		out = append(out, rField{name: fmt.Sprint(len(out)), ty: p.ty(), pub: pub})
		p.eat(",")
	}
	return out
}

func (p *rparser) namedFields() []rField {
	var out []rField
	p.expect("{")
	for !p.eat("}") {
		p.attrs()
		pub := p.skipVis()
		f := rField{name: p.ident(), pub: pub}
		p.expect(":")
		f.ty = p.ty()
		out = append(out, f)
		p.eat(",")
	}
	return out
}
