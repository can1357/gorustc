package compute

import (
	"fmt"
	"strings"
	"unicode"
)

// A mini parser for the Rust subset used by testdata/*.rs: struct, enum,
// union, trait, extern type and type alias items with attributes, and the
// type grammar the layout tests need.

type rsTok struct {
	s    string
	line int
	kind byte // 'i' ident, 'n' number, 's' string, 'l' lifetime, 'p' punct
}

func rsLex(src string) []rsTok {
	var out []rsTok
	line := 1
	i := 0
	puncts := []string{"..=", "::", "->", "..", "=>"}
	for i < len(src) {
		c := src[i]
		switch {
		case c == '\n':
			line++
			i++
		case c == ' ' || c == '\t' || c == '\r':
			i++
		case strings.HasPrefix(src[i:], "//"):
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case c == '"':
			j := i + 1
			for src[j] != '"' {
				j++
			}
			out = append(out, rsTok{src[i+1 : j], line, 's'})
			i = j + 1
		case c == '\'':
			j := i + 1
			for j < len(src) && (unicode.IsLetter(rune(src[j])) || src[j] == '_') {
				j++
			}
			out = append(out, rsTok{src[i:j], line, 'l'})
			i = j
		case unicode.IsLetter(rune(c)) || c == '_':
			j := i
			for j < len(src) && (unicode.IsLetter(rune(src[j])) || unicode.IsDigit(rune(src[j])) || src[j] == '_') {
				j++
			}
			out = append(out, rsTok{src[i:j], line, 'i'})
			i = j
		case unicode.IsDigit(rune(c)):
			j := i
			for j < len(src) && (unicode.IsLetter(rune(src[j])) || unicode.IsDigit(rune(src[j])) || src[j] == '_') {
				j++
			}
			out = append(out, rsTok{strings.ReplaceAll(src[i:j], "_", ""), line, 'n'})
			i = j
		default:
			p := string(c)
			for _, q := range puncts {
				if strings.HasPrefix(src[i:], q) {
					p = q
					break
				}
			}
			out = append(out, rsTok{p, line, 'p'})
			i += len(p)
		}
	}
	return out
}

// rsType is a parsed type expression.
type rsType struct {
	kind  string // "path", "ref", "ptr", "tuple", "array", "slice", "never", "dyn", "fn", "pat"
	name  string // path last segment; dyn principal
	args  []*rsType
	mut   bool
	len   uint64 // array length
	extra []string
	// pattern: ranges (lo, hi) as strings, "" for open bounds; notnull.
	ranges  [][2]string
	notNull bool
	abi     string
}

type rsField struct {
	name string
	ty   *rsType
}

type rsVariant struct {
	name   string
	fields []rsField
	discr  string // "" if implicit
}

type rsParam struct {
	name    string
	unsized bool
	def     *rsType
}

type rsItem struct {
	kind     string // struct enum union type trait extern
	name     string
	line     int
	dump     bool
	repr     []string
	lang     string
	params   []rsParam
	variants []rsVariant
	alias    *rsType
	// fn items
	abi      string
	inputs   []*rsType
	output   *rsType
	unsafeFn bool
	attrs    []string
}

type rsParser struct {
	toks []rsTok
	pos  int
}

func (p *rsParser) peek() rsTok {
	if p.pos >= len(p.toks) {
		return rsTok{kind: 'e'}
	}
	return p.toks[p.pos]
}
func (p *rsParser) next() rsTok { t := p.peek(); p.pos++; return t }
func (p *rsParser) is(s string) bool {
	t := p.peek()
	return t.kind != 's' && t.s == s
}
func (p *rsParser) eat(s string) bool {
	if p.is(s) {
		p.pos++
		return true
	}
	return false
}
func (p *rsParser) expect(s string) {
	if !p.eat(s) {
		panic(fmt.Sprintf("line %d: expected %q, found %q", p.peek().line, s, p.peek().s))
	}
}

// skipGroup skips a balanced bracket group starting at the current token.
func (p *rsParser) skipGroup() {
	depth := 0
	for {
		t := p.next()
		switch t.s {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			depth--
		}
		if depth == 0 {
			return
		}
	}
}

func rsParse(src string) []*rsItem {
	p := &rsParser{toks: rsLex(src)}
	var items []*rsItem
	for p.peek().kind != 'e' {
		it := &rsItem{}
		for p.is("#") {
			p.next()
			inner := p.eat("!")
			p.expect("[")
			if inner {
				p.pos--
				p.skipGroup()
				continue
			}
			name := p.next().s
			switch name {
			case "rustc_dump_layout":
				it.dump = true
				p.skipGroup()
				p.expect("]")
			case "repr":
				p.expect("(")
				for !p.eat(")") {
					r := p.next().s
					if p.is("(") {
						p.next()
						r += "(" + p.next().s + ")"
						p.expect(")")
					}
					it.repr = append(it.repr, r)
					p.eat(",")
				}
				p.expect("]")
			case "lang":
				p.expect("=")
				it.lang = p.next().s
				p.expect("]")
			default:
				it.attrs = append(it.attrs, name)
				for !p.eat("]") {
					if p.is("(") || p.is("[") {
						p.skipGroup()
					} else {
						p.next()
					}
				}
			}
		}
		if p.eat("pub") {
			if p.is("(") {
				p.skipGroup()
			}
		}
		t := p.next()
		it.line = t.line
		switch t.s {
		case "use":
			for !p.eat(";") {
				p.next()
			}
			continue
		case "unsafe":
			if p.is("fn") || p.peek().kind == 'i' && p.toks[p.pos+1].kind == 's' && p.toks[p.pos+2].s == "fn" {
				it.unsafeFn = true
				p.parseFnItem(it)
				break
			}
			p.expect("extern")
			p.next() // "C"
			p.expect("{")
			p.expect("type")
			it.kind, it.name = "extern", p.next().s
			p.expect(";")
			p.expect("}")
		case "fn", "extern":
			p.pos--
			p.parseFnItem(it)
		case "trait":
			it.kind, it.name = "trait", p.next().s
			p.skipGroup()
		case "type":
			it.kind, it.name = "type", p.next().s
			p.expect("=")
			it.alias = p.parseType()
			p.expect(";")
		case "struct", "union", "enum":
			it.kind, it.name = t.s, p.next().s
			it.params = p.parseGenerics()
			if p.eat("where") {
				for !p.is("{") {
					p.next()
				}
			}
			switch {
			case t.s == "enum":
				p.expect("{")
				for !p.eat("}") {
					v := rsVariant{name: p.next().s}
					v.fields = p.parseFields()
					if p.eat("=") {
						if p.eat("-") {
							v.discr = "-"
						}
						v.discr += p.next().s
					}
					it.variants = append(it.variants, v)
					p.eat(",")
				}
			default:
				fs := p.parseFields()
				p.eat(";")
				it.variants = []rsVariant{{name: it.name, fields: fs}}
			}
		default:
			panic(fmt.Sprintf("line %d: unexpected %q", t.line, t.s))
		}
		items = append(items, it)
	}
	return items
}

func (p *rsParser) parseGenerics() []rsParam {
	var ps []rsParam
	if !p.eat("<") {
		return nil
	}
	for !p.eat(">") {
		t := p.next()
		if t.kind == 'l' {
			if p.eat(":") {
				for !p.is(",") && !p.is(">") {
					p.next()
				}
			}
			p.eat(",")
			continue
		}
		pr := rsParam{name: t.s}
		if p.eat(":") {
			for !p.is(",") && !p.is(">") && !p.is("=") {
				if p.eat("?") {
					if p.next().s == "Sized" {
						pr.unsized = true
					}
					continue
				}
				p.next()
			}
		}
		if p.eat("=") {
			pr.def = p.parseType()
		}
		ps = append(ps, pr)
		p.eat(",")
	}
	return ps
}

func (p *rsParser) parseFields() []rsField {
	var fs []rsField
	switch {
	case p.eat("("):
		for i := 0; !p.eat(")"); i++ {
			p.eat("pub")
			fs = append(fs, rsField{name: fmt.Sprint(i), ty: p.parseType()})
			p.eat(",")
		}
	case p.eat("{"):
		for !p.eat("}") {
			p.eat("pub")
			n := p.next().s
			p.expect(":")
			fs = append(fs, rsField{name: n, ty: p.parseType()})
			p.eat(",")
		}
	}
	return fs
}

func (p *rsParser) parseType() *rsType {
	switch {
	case p.eat("!"):
		return &rsType{kind: "never"}
	case p.eat("&"):
		if p.peek().kind == 'l' {
			p.next()
		}
		m := p.eat("mut")
		return &rsType{kind: "ref", mut: m, args: []*rsType{p.parseType()}}
	case p.eat("*"):
		m := p.next().s == "mut"
		return &rsType{kind: "ptr", mut: m, args: []*rsType{p.parseType()}}
	case p.eat("("):
		t := &rsType{kind: "tuple"}
		for !p.eat(")") {
			t.args = append(t.args, p.parseType())
			p.eat(",")
		}
		if len(t.args) == 1 && t.args[0].kind == "dyn" {
			return t.args[0]
		}
		return t
	case p.eat("["):
		el := p.parseType()
		if p.eat(";") {
			n := p.next().s
			var v uint64
			fmt.Sscan(n, &v)
			p.expect("]")
			return &rsType{kind: "array", args: []*rsType{el}, len: v}
		}
		p.expect("]")
		return &rsType{kind: "slice", args: []*rsType{el}}
	case p.eat("dyn"):
		t := &rsType{kind: "dyn", name: p.next().s}
		for p.eat("+") {
			t.extra = append(t.extra, p.next().s)
		}
		return t
	case p.is("fn") || p.is("extern") || p.is("unsafe"):
		t := &rsType{kind: "fn", abi: "Rust"}
		if p.eat("unsafe") {
			t.extra = append(t.extra, "unsafe")
		}
		if p.eat("extern") {
			t.abi = p.next().s
		}
		p.expect("fn")
		p.expect("(")
		for !p.eat(")") {
			t.args = append(t.args, p.parseType())
			p.eat(",")
		}
		ret := &rsType{kind: "tuple"}
		if p.eat("->") {
			ret = p.parseType()
		}
		t.args = append(t.args, ret)
		return t
	}
	name := p.next().s
	for p.eat("::") {
		name = p.next().s
	}
	if name == "pattern_type" {
		p.expect("!")
		p.expect("(")
		t := &rsType{kind: "pat", args: []*rsType{p.parseType()}}
		p.expect("is")
		if p.eat("!") {
			p.expect("null")
			t.notNull = true
		} else {
			for {
				var r [2]string
				r[0] = p.parseBound()
				incl := p.is("..=")
				p.next()
				if p.is("|") || p.is(")") {
					r[1] = ""
				} else {
					r[1] = p.parseBound()
					if !incl {
						r[1] = "<" + r[1]
					}
				}
				t.ranges = append(t.ranges, r)
				if !p.eat("|") {
					break
				}
			}
		}
		p.expect(")")
		return t
	}
	t := &rsType{kind: "path", name: name}
	if p.eat("<") {
		for !p.eat(">") {
			if p.peek().kind == 'l' {
				p.next()
			} else {
				t.args = append(t.args, p.parseType())
			}
			p.eat(",")
		}
	}
	return t
}

func (p *rsParser) parseBound() string {
	if p.is("..") || p.is("..=") {
		return ""
	}
	s := ""
	if p.eat("-") {
		s = "-"
	}
	return s + p.next().s
}

func (p *rsParser) parseFnItem(it *rsItem) {
	it.kind, it.abi = "fn", "Rust"
	if p.eat("extern") {
		it.abi = p.next().s
	}
	p.expect("fn")
	it.name = p.next().s
	p.expect("(")
	for !p.eat(")") {
		p.next()
		p.expect(":")
		it.inputs = append(it.inputs, p.parseType())
		p.eat(",")
	}
	it.output = &rsType{kind: "tuple"}
	if p.eat("->") {
		it.output = p.parseType()
	}
	p.skipGroup()
}
