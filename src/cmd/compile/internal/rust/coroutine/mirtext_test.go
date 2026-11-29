package coroutine

// A parser of rustc's MIR text (`-Zdump-mir` / `--emit=mir` output) into
// mir.Body values of a test world, so that test inputs and expected
// outputs can be transcribed from real rustc dumps. Statements this MIR
// does not model (FakeRead, PlaceMention, Retag, AscribeUserType,
// Coverage, BackwardIncompatibleDropHint, fake borrows) are dropped, and
// falseEdge/falseUnwind become gotos to their real target.

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

type tokKind uint8

const (
	tEOF tokKind = iota
	tIdent
	tNum
	tStr
	tChar
	tLifetime
	tPunct
	// tClosure is `{closure@SPAN}` / `{coroutine@SPAN}` / `{static
	// coroutine@SPAN}`; text is SPAN.
	tClosure
	// tCoroutine is a desugared coroutine or coroutine-closure type such
	// as `{async fn body of f()}` or `{async block@SPAN}`; text is the
	// text between the braces.
	tCoroutine
)

type token struct {
	kind tokKind
	text string
	line int
}

func lexMir(src string) []token {
	var toks []token
	line := 1
	i := 0
	for i < len(src) {
		c := src[i]
		switch {
		case c == '\n':
			line++
			i++
		case c == ' ' || c == '\t' || c == '\r':
			i++
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case strings.HasPrefix(src[i:], "{closure@") || strings.HasPrefix(src[i:], "{coroutine@") || strings.HasPrefix(src[i:], "{static coroutine@"):
			at := strings.IndexByte(src[i:], '@')
			end := strings.IndexByte(src[i:], '}')
			toks = append(toks, token{tClosure, src[i+at+1 : i+end], line})
			i += end + 1
		case strings.HasPrefix(src[i:], "{async ") || strings.HasPrefix(src[i:], "{gen "):
			end := strings.IndexByte(src[i:], '}')
			toks = append(toks, token{tCoroutine, src[i+1 : i+end], line})
			i += end + 1
		case strings.HasPrefix(src[i:], "{closure#") || strings.HasPrefix(src[i:], "{synthetic#"):
			// A disambiguated path segment of a closure-like body.
			end := strings.IndexByte(src[i:], '}')
			toks = append(toks, token{tIdent, src[i : i+end+1], line})
			i += end + 1
		case c == '"':
			j := i + 1
			for j < len(src) && src[j] != '"' {
				if src[j] == '\\' {
					j++
				}
				j++
			}
			toks = append(toks, token{tStr, src[i+1 : j], line})
			i = j + 1
		case c == '\'':
			if i+2 < len(src) && src[i+2] == '\'' {
				toks = append(toks, token{tChar, src[i+1 : i+2], line})
				i += 3
				continue
			}
			j := i + 1
			for j < len(src) && (isIdentByte(src[j]) || src[j] == '?') {
				j++
			}
			toks = append(toks, token{tLifetime, src[i:j], line})
			i = j
		case isIdentStart(c):
			j := i
			for j < len(src) && isIdentByte(src[j]) {
				j++
			}
			toks = append(toks, token{tIdent, src[i:j], line})
			i = j
		case c >= '0' && c <= '9':
			j := i
			for j < len(src) && (isIdentByte(src[j]) || (src[j] == '.' && j+1 < len(src) && src[j+1] >= '0' && src[j+1] <= '9')) {
				j++
			}
			toks = append(toks, token{tNum, src[i:j], line})
			i = j
		default:
			for _, p := range []string{"::", "->", "=>", ".."} {
				if strings.HasPrefix(src[i:], p) {
					toks = append(toks, token{tPunct, p, line})
					i += len(p)
					goto next
				}
			}
			toks = append(toks, token{tPunct, string(c), line})
			i++
		next:
		}
	}
	return append(toks, token{tEOF, "", line})
}

func isIdentStart(c byte) bool { return c == '_' || unicode.IsLetter(rune(c)) }
func isIdentByte(c byte) bool  { return isIdentStart(c) || (c >= '0' && c <= '9') }

// mirParser parses MIR text against a world.
type mirParser struct {
	w    *world
	toks []token
	pos  int

	body   *mir.Body
	locals map[mir.Local]mir.LocalDecl
	// promotedTy is the type given to `const f::promoted[N]` operands.
	promotedTy *ty.Ty
	// destTy is the type of the place being assigned, for `[]`.
	destTy *ty.Ty
	// bodyDef is the def of the body being parsed.
	bodyDef base.DefId
	// implSelf is the self type of the last `<impl T>` path segment.
	implSelf *ty.Ty
}

func newMirParser(w *world, src string) *mirParser {
	return &mirParser{w: w, toks: lexMir(src)}
}

func (p *mirParser) peek() token { return p.toks[p.pos] }
func (p *mirParser) peekN(n int) token {
	if p.pos+n < len(p.toks) {
		return p.toks[p.pos+n]
	}
	return p.toks[len(p.toks)-1]
}
func (p *mirParser) next() token {
	t := p.toks[p.pos]
	if t.kind != tEOF {
		p.pos++
	}
	return t
}
func (p *mirParser) is(text string) bool {
	t := p.peek()
	return (t.kind == tPunct || t.kind == tIdent) && t.text == text
}
func (p *mirParser) eat(text string) bool {
	if p.is(text) {
		p.pos++
		return true
	}
	return false
}
func (p *mirParser) fail(format string, args ...any) {
	t := p.peek()
	p.w.t.Fatalf("mirtext: line %d near %q: %s", t.line, t.text, fmt.Sprintf(format, args...))
}
func (p *mirParser) expect(text string) {
	if !p.eat(text) {
		p.fail("expected %q", text)
	}
}
func (p *mirParser) expectEOF() {
	if p.peek().kind != tEOF {
		p.fail("trailing input")
	}
}
func (p *mirParser) ident() string {
	t := p.next()
	if t.kind != tIdent {
		p.pos--
		p.fail("expected identifier")
	}
	return t.text
}
func (p *mirParser) number() uint64 {
	t := p.next()
	n, err := strconv.ParseUint(strings.ReplaceAll(t.text, "_", ""), 10, 64)
	if t.kind != tNum || err != nil {
		p.pos--
		p.fail("expected number")
	}
	return n
}

// localOf parses `_N`.
func (p *mirParser) local() mir.Local {
	s := p.ident()
	n, err := strconv.Atoi(strings.TrimPrefix(s, "_"))
	if !strings.HasPrefix(s, "_") || err != nil {
		p.pos--
		p.fail("expected local")
	}
	return mir.Local(n)
}

func (p *mirParser) block() mir.BasicBlock {
	s := p.ident()
	n, err := strconv.Atoi(strings.TrimPrefix(s, "bb"))
	if !strings.HasPrefix(s, "bb") || err != nil {
		p.pos--
		p.fail("expected basic block")
	}
	return mir.BasicBlock(n)
}

// ---------------------------------------------------------------------------
// Types

var primTys = map[string]*ty.Ty{
	"bool": ty.Types.Bool, "char": ty.Types.Char, "str": ty.Types.Str,
	"i8": ty.Types.I8, "i16": ty.Types.I16, "i32": ty.Types.I32, "i64": ty.Types.I64, "i128": ty.Types.I128, "isize": ty.Types.Isize,
	"u8": ty.Types.U8, "u16": ty.Types.U16, "u32": ty.Types.U32, "u64": ty.Types.U64, "u128": ty.Types.U128, "usize": ty.Types.Usize,
	"f32": ty.Types.F32, "f64": ty.Types.F64,
}

func (p *mirParser) parseTy() *ty.Ty {
	switch {
	case p.eat("("):
		var tys []*ty.Ty
		for !p.eat(")") {
			tys = append(tys, p.parseTy())
			if !p.eat(",") {
				p.expect(")")
				break
			}
		}
		return ty.NewTup(tys...)
	case p.eat("["):
		elem := p.parseTy()
		if p.eat(";") {
			n := p.number()
			p.expect("]")
			return ty.NewArrayUsize(elem, n)
		}
		p.expect("]")
		return ty.NewSlice(elem)
	case p.eat("&"):
		if p.peek().kind == tLifetime {
			p.next()
		}
		m := ty.Immut
		if p.eat("mut") {
			m = ty.Mut
		}
		return ty.NewRef(p.parseTy(), m)
	case p.eat("*"):
		m := ty.Immut
		if p.eat("mut") {
			m = ty.Mut
		} else {
			p.expect("const")
		}
		return ty.NewPtr(p.parseTy(), m)
	case p.eat("!"):
		return ty.Types.Never
	case p.is("fn") || p.is("unsafe") || p.is("extern"):
		return p.parseFnPtr()
	case p.eat("impl"):
		// An opaque type of a pre-analysis body (`impl Future<Output =
		// ()>`): a field-less stand-in struct named by its text.
		text := "impl"
		depth := 0
		for {
			t := p.peek()
			if depth == 0 && (t.text == ";" || t.text == "," || t.text == ">" || t.text == ")" || t.text == "as" || t.text == "]") {
				break
			}
			switch t.text {
			case "<", "(", "[":
				depth++
			case ">", ")", "]":
				depth--
			}
			if t.text == "=" || t.text == "," || text == "impl" {
				text += " "
			}
			text += p.next().text
			if t.text == "=" || t.text == "," {
				text += " "
			}
		}
		if d, ok := p.w.names[text]; ok {
			return p.w.typeOf[d]
		}
		params := p.w.params
		a := p.w.unitStruct(text, nil)
		p.w.params = params
		return p.w.typeOf[a.Did]
	case p.peek().kind == tCoroutine:
		text := p.next().text
		if t, ok := p.w.bodyTys[p.bodyDef][text]; ok {
			return t
		}
		if t, ok := p.w.coroutineTys[text]; ok {
			return t
		}
		p.fail("no coroutine type registered for %q (set w.coroutineTys)", text)
	case p.peek().kind == tClosure:
		span := p.next().text
		if t, ok := p.w.closureTys[span]; ok {
			return t
		}
		if t, ok := p.w.closureTys["*"]; ok {
			return t
		}
		p.fail("no closure type registered for span %q (set w.closureTys)", span)
	case p.eat("<"):
		self := p.parseTy()
		p.expect("as")
		tsegs, targs := p.parsePathSegs()
		p.expect(">")
		p.expect("::")
		name := p.ident()
		def := p.w.lookup(tsegs[len(tsegs)-1] + "::" + name)
		args := append([]*ty.Ty{self}, targs[len(targs)-1]...)
		return ty.NewProjection(def, ty.NewArgsFromTys(args...))
	}
	segs, args := p.parsePathSegs()
	name := segs[len(segs)-1]
	if t, ok := primTys[name]; ok && len(segs) == 1 {
		return t
	}
	if t, ok := p.w.params[name]; ok && len(segs) == 1 {
		return t
	}
	d, ok := p.w.names[name]
	if !ok {
		p.fail("unknown type %q", name)
	}
	a := p.w.adts[d]
	if a == nil {
		p.fail("%q is not an ADT", name)
	}
	return ty.NewAdt(a, p.fillArgs(d, args))
}

func (p *mirParser) parseFnPtr() *ty.Ty {
	safety := ty.Safe
	abi := ty.AbiRust
	if p.eat("unsafe") {
		safety = ty.Unsafe
	}
	if p.eat("extern") {
		s := p.next().text
		a, ok := ty.ParseAbi(s)
		if !ok {
			p.fail("unknown ABI %q", s)
		}
		abi = a
	}
	p.expect("fn")
	p.expect("(")
	var in []*ty.Ty
	for !p.eat(")") {
		in = append(in, p.parseTy())
		if !p.eat(",") {
			p.expect(")")
			break
		}
	}
	out := ty.Types.Unit
	if p.eat("->") {
		out = p.parseTy()
	}
	return ty.NewFnPtr(ty.NewFnSig(in, out, false, safety, abi))
}

// parseGenericArgs parses `<T, U>` after an optional `::`.
func (p *mirParser) parseGenericArgs() []*ty.Ty {
	var args []*ty.Ty
	p.expect("<")
	for !p.eat(">") {
		if p.peek().kind == tLifetime {
			p.next()
		} else {
			args = append(args, p.parseTy())
		}
		if !p.eat(",") {
			p.expect(">")
			break
		}
	}
	return args
}

// parsePathSegs parses `a::b::<T>::c<U>` and returns the segment names
// and the generic args attached to each segment.
func (p *mirParser) parsePathSegs() ([]string, [][]*ty.Ty) {
	var segs []string
	var args [][]*ty.Ty
	for {
		if p.is("<") && p.peekN(1).text == "impl" {
			// `<impl T>`: an inherent impl segment.
			p.next()
			p.next()
			p.implSelf = p.parseTy()
			p.expect(">")
			segs = append(segs, "<impl>")
			args = append(args, nil)
			p.expect("::")
			continue
		}
		segs = append(segs, p.ident())
		var a []*ty.Ty
		if p.is("<") {
			a = p.parseGenericArgs()
		} else if p.is("::") && p.peekN(1).text == "<" && p.peekN(2).text != "impl" {
			p.next()
			a = p.parseGenericArgs()
		}
		args = append(args, a)
		if p.is("::") && p.peekN(1).text == "<" && p.peekN(2).text == "impl" {
			p.next()
			continue
		}
		if !(p.is("::") && p.peekN(1).kind == tIdent) {
			return segs, args
		}
		p.next()
	}
}

// fillArgs completes the explicit args of item d (all segments flattened)
// with parameter defaults.
func (p *mirParser) fillArgs(d base.DefId, segArgs [][]*ty.Ty) ty.GenericArgs {
	var explicit []*ty.Ty
	for _, a := range segArgs {
		explicit = append(explicit, a...)
	}
	g := p.w.tcx.GenericsOf(d)
	n := g.Count()
	out := make([]ty.GenericArg, 0, n)
	for i := range n {
		if i < len(explicit) {
			out = append(out, ty.TypeArg(explicit[i]))
			continue
		}
		pd := g.ParamAt(p.w.tcx, i)
		dv, ok := pd.DefaultValue(p.w.tcx)
		if !ok {
			p.fail("missing generic argument %d of %v", i, d)
		}
		out = append(out, ty.TypeArg(ty.Instantiate(dv.ExpectTy(), ty.NewArgs(out...))))
	}
	return ty.NewArgs(out...)
}

// ---------------------------------------------------------------------------
// Bodies

// parseBodies parses every body of a dump (an item followed by its
// promoteds, in any order).
func (p *mirParser) parseBodies() []*mir.Body {
	var out []*mir.Body
	for p.peek().kind != tEOF {
		if p.is("alloc") || strings.HasPrefix(p.peek().text, "ALLOC") {
			p.skipAlloc()
			continue
		}
		out = append(out, p.parseBody())
	}
	return out
}

func (p *mirParser) skipAlloc() {
	for !p.eat("{") {
		p.next()
	}
	for depth := 1; depth > 0; {
		switch p.next().text {
		case "{":
			depth++
		case "}":
			depth--
		}
	}
}

func (p *mirParser) parseBody() *mir.Body {
	p.locals = map[mir.Local]mir.LocalDecl{}
	isFn := p.eat("fn")
	if !isFn && !p.eat("const") && !p.eat("static") {
		p.fail("expected fn/const/static")
	}
	var segs []string
	for {
		segs = append(segs, p.ident())
		if !p.eat("::") {
			break
		}
	}
	promoted := mir.NoPromoted
	if segs[len(segs)-1] == "promoted" {
		p.expect("[")
		promoted = mir.SomePromoted(mir.Promoted(p.number()))
		p.expect("]")
		segs = segs[:len(segs)-1]
	}
	name := segs[len(segs)-1]
	if full := strings.Join(segs, "::"); len(segs) >= 2 && p.w.names[full].IsValid() {
		name = full
	} else if len(segs) >= 2 {
		if d, ok := p.w.names[segs[len(segs)-2]+"::"+name]; ok {
			_ = d
			name = segs[len(segs)-2] + "::" + name
		}
	}
	def := p.w.lookup(name)
	p.bodyDef = def
	p.setScopeFor(def)
	var yieldTy *ty.Ty
	var layout *mir.CoroutineLayout
	argCount := 0
	var ret *ty.Ty
	if isFn {
		p.expect("(")
		for !p.eat(")") {
			l := p.local()
			p.expect(":")
			p.locals[l] = mir.NewLocalDecl(p.parseTy(), base.Span{}).Immutable()
			argCount++
			if !p.eat(",") {
				p.expect(")")
				break
			}
		}
		p.expect("->")
		ret = p.parseTy()
		if p.eat("yields") {
			yieldTy = p.parseTy()
		}
		p.expect("{")
		if p.is("coroutine") && p.peekN(1).text == "layout" {
			layout = p.parseCoroutineLayout()
		}
	} else {
		p.expect(":")
		ret = p.parseTy()
		p.expect("=")
		p.expect("{")
	}
	scopes := []mir.SourceScopeData{{ParentScope: mir.NoSourceScope, InlinedParentScope: mir.NoSourceScope}}
	var debug []mir.VarDebugInfo
	scopeStack := []mir.SourceScope{mir.OutermostSourceScope}
	for !strings.HasPrefix(p.peek().text, "bb") {
		cur := scopeStack[len(scopeStack)-1]
		switch {
		case p.eat("debug"):
			n := p.ident()
			p.expect("=>")
			if p.eat("const") {
				for !p.eat(";") {
					p.next()
				}
				continue
			}
			pl := p.parsePlace()
			p.expect(";")
			debug = append(debug, mir.VarDebugInfo{Name: n, SourceInfo: mir.SourceInfo{Scope: cur}, Place: pl})
		case p.is("coroutine") && p.peekN(1).text == "debug":
			p.next()
			p.next()
			n := p.ident()
			p.expect("=>")
			s := p.savedLocal()
			p.expect(";")
			if layout == nil || s >= len(layout.FieldTys) {
				p.fail("coroutine debug of unknown saved local")
			}
			layout.FieldTys[s].DebuginfoName = n
			layout.FieldTys[s].SourceInfo.Scope = cur
		case p.eat("let"):
			m := ty.Immut
			if p.eat("mut") {
				m = ty.Mut
			}
			l := p.local()
			p.expect(":")
			d := mir.NewLocalDecl(p.parseTy(), base.Span{})
			d.Mutability = m
			d.SourceInfo.Scope = cur
			p.locals[l] = d
			p.expect(";")
		case p.eat("scope"):
			n := int(p.number())
			if p.is("(") {
				p.fail("inlined scopes are not supported")
			}
			p.expect("{")
			for len(scopes) <= n {
				scopes = append(scopes, mir.SourceScopeData{ParentScope: mir.NoSourceScope, InlinedParentScope: mir.NoSourceScope})
			}
			scopes[n].ParentScope = cur
			scopeStack = append(scopeStack, mir.SourceScope(n))
		case p.eat("}"):
			scopeStack = scopeStack[:len(scopeStack)-1]
		default:
			p.fail("unexpected declaration")
		}
	}
	nlocals := 0
	for l := range p.locals {
		nlocals = max(nlocals, int(l)+1)
	}
	decls := make([]mir.LocalDecl, nlocals)
	for l := range nlocals {
		d, ok := p.locals[mir.Local(l)]
		if !ok {
			p.fail("local _%d not declared", l)
		}
		decls[l] = d
	}
	if decls[0].Ty != ret {
		p.fail("return local type %v differs from signature %v", decls[0].Ty, ret)
	}
	source := mir.MirSource{Instance: ty.Item(def), Promoted: promoted}
	var co *mir.CoroutineInfo
	if yieldTy != nil || layout != nil {
		co = &mir.CoroutineInfo{YieldTy: yieldTy, CoroutineLayout: layout, CoroutineKind: p.w.coroutineKinds[def]}
		if yieldTy != nil {
			co.ResumeTy = decls[2].Ty
			// The resume argument of async/gen desugarings is a `mut`
			// binding (`mut _task_context`); signatures do not show it.
			if co.CoroutineKind.Tag == ty.DesugaredCoroutine {
				decls[2].Mutability = ty.Mut
			}
		}
	}
	p.body = mir.NewBody(source, nil, scopes, decls, argCount, debug, base.Span{}, co)
	var blocks []mir.BasicBlockData
	for !p.eat("}") {
		bb := p.block()
		if int(bb) != len(blocks) {
			p.fail("blocks out of order")
		}
		var d mir.BasicBlockData
		if p.eat("(") {
			p.expect("cleanup")
			p.expect(")")
			d.IsCleanup = true
		}
		p.expect(":")
		p.expect("{")
		for !p.eat("}") {
			if p.isTerminatorStart() {
				d.Terminator = &mir.Terminator{Kind: p.parseTerminator()}
			} else if s, ok := p.parseStatement(); ok {
				d.Statements = append(d.Statements, s)
			}
			p.expect(";")
		}
		if d.Terminator == nil {
			p.fail("block %v without terminator", bb)
		}
		blocks = append(blocks, d)
	}
	p.body.BasicBlocks.SetBlocks(blocks)
	p.body.IsPolymorphic = p.body.HasParam()
	return p.body
}

// savedLocal parses `_sN`.
func (p *mirParser) savedLocal() int {
	s := p.ident()
	n, err := strconv.Atoi(strings.TrimPrefix(s, "_s"))
	if !strings.HasPrefix(s, "_s") || err != nil {
		p.pos--
		p.fail("expected saved local")
	}
	return n
}

// parseCoroutineLayout parses the `coroutine layout { ... }` block of a
// transformed coroutine body. Variant source infos are dummies.
func (p *mirParser) parseCoroutineLayout() *mir.CoroutineLayout {
	p.expect("coroutine")
	p.expect("layout")
	p.expect("{")
	l := &mir.CoroutineLayout{}
	for p.eat("field") {
		if s := p.savedLocal(); s != len(l.FieldTys) {
			p.fail("saved locals out of order")
		}
		p.expect(":")
		f := mir.CoroutineSavedTy{Ty: p.parseTy()}
		if p.eat("(") {
			for _, w := range []string{"ignored", "for", "traits", ")"} {
				p.expect(w)
			}
			f.IgnoreForTraits = true
		}
		p.expect(";")
		l.FieldTys = append(l.FieldTys, f)
	}
	p.expect("variant_fields")
	p.expect("=")
	p.expect("{")
	for !p.eat("}") {
		p.ident()
		p.expect("(")
		if v := int(p.number()); v != len(l.VariantFields) {
			p.fail("variants out of order")
		}
		p.expect(")")
		p.expect(":")
		p.expect("[")
		fields := []mir.CoroutineSavedLocal{}
		for !p.eat("]") {
			fields = append(fields, mir.CoroutineSavedLocal(p.savedLocal()))
			if !p.eat(",") {
				p.expect("]")
				break
			}
		}
		if len(fields) == 0 {
			fields = nil
		}
		p.expect(",")
		l.VariantFields = append(l.VariantFields, fields)
		l.VariantSourceInfo = append(l.VariantSourceInfo, mir.SourceInfo{})
	}
	p.expect("storage_conflicts")
	p.expect("=")
	p.expect("BitMatrix")
	p.expect("(")
	dims := p.next().text
	rs, cs, _ := strings.Cut(dims, "x")
	rows, err1 := strconv.Atoi(rs)
	cols, err2 := strconv.Atoi(cs)
	if err1 != nil || err2 != nil {
		p.fail("bad BitMatrix dimensions %q", dims)
	}
	p.expect(")")
	l.StorageConflicts = mir.NewBitMatrix(rows, cols)
	p.expect("{")
	for !p.eat("}") {
		p.expect("(")
		r := p.savedLocal()
		p.expect(",")
		c := p.savedLocal()
		p.expect(")")
		l.StorageConflicts.Insert(r, c)
		if !p.eat(",") {
			p.expect("}")
			break
		}
	}
	p.expect("}")
	return l
}

// setScopeFor puts the generic parameters of def (and its parents) in
// scope for type parsing.
func (p *mirParser) setScopeFor(def base.DefId) {
	p.w.params = map[string]*ty.Ty{}
	g := p.w.tcx.GenericsOf(def)
	for i := range g.Count() {
		pd := g.ParamAt(p.w.tcx, i)
		p.w.params[pd.Name] = ty.NewParam(pd.Index, pd.Name)
	}
}

func (p *mirParser) decls() []mir.LocalDecl { return p.body.LocalDecls }

// ---------------------------------------------------------------------------
// Places and operands

func (p *mirParser) parsePlace() mir.Place {
	var pl mir.Place
	if p.eat("(") {
		if p.eat("*") {
			pl = p.parsePlace().Deref()
			p.expect(")")
		} else {
			inner := p.parsePlace()
			switch {
			case p.eat("."):
				f := p.number()
				p.expect(":")
				pl = inner.ProjectDeeper(mir.FieldElem(mir.FieldIdx(f), p.parseTy()))
			case p.eat("as"):
				pl = p.parseCastElem(inner)
			default:
				p.fail("bad place projection")
			}
			p.expect(")")
		}
	} else {
		pl = mir.PlaceFromLocal(p.local())
	}
	for p.is("[") {
		p.next()
		switch {
		case p.peek().kind == tIdent:
			pl = pl.ProjectDeeper(mir.IndexElem(p.local()))
		case p.eat("-"):
			off := p.number()
			p.expect("of")
			pl = pl.ProjectDeeper(mir.ConstantIndexElem(off, p.number(), true))
		case p.eat(":"):
			p.expect("-")
			pl = pl.ProjectDeeper(mir.SubsliceElem(0, p.number(), true))
		default:
			from := p.number()
			switch {
			case p.eat("of"):
				pl = pl.ProjectDeeper(mir.ConstantIndexElem(from, p.number(), false))
			case p.eat(".."):
				pl = pl.ProjectDeeper(mir.SubsliceElem(from, p.number(), false))
			case p.eat(":"):
				to := uint64(0)
				if p.eat("-") {
					to = p.number()
				}
				pl = pl.ProjectDeeper(mir.SubsliceElem(from, to, true))
			default:
				p.fail("bad index projection")
			}
		}
		p.expect("]")
	}
	return pl
}

// parseCastElem parses the target of `(place as X)`: a variant name of the
// place's enum type, or `variant#N`.
func (p *mirParser) parseCastElem(inner mir.Place) mir.Place {
	name := p.ident()
	if name == "variant" && p.eat("#") {
		return inner.ProjectDeeper(mir.DowncastElem("", mir.VariantIdx(p.number())))
	}
	t := mirutil.PlaceTyOf(p.w.tcx, p.decls(), inner).Ty
	if t.Kind() == ty.Adt && t.AdtDef().IsEnum() {
		for i, v := range t.AdtDef().Variants {
			if v.Name == name {
				return inner.ProjectDeeper(mir.DowncastElem(name, mir.VariantIdx(i)))
			}
		}
	}
	p.fail("no variant %q of %v", name, t)
	return mir.Place{}
}

func (p *mirParser) parseOperand() mir.Operand {
	switch {
	case p.eat("copy"):
		return mir.CopyOf(p.parsePlace())
	case p.eat("move"):
		return mir.MoveOf(p.parsePlace())
	case p.eat("const"):
		return mir.ConstantOf(p.parseConst())
	}
	for _, c := range []mir.RuntimeChecks{mir.UbChecks, mir.ContractChecks, mir.OverflowChecks} {
		if p.eat(c.Name()) {
			if p.eat("(") {
				p.expect(")")
			}
			return mir.RuntimeChecksOf(c)
		}
	}
	return mir.ConstantOf(p.parseFnItem())
}

// parseFnItem parses a function path: `foo`, `foo::<T>`, `Foo::new`,
// `<T as Trait>::m::<U>`.
func (p *mirParser) parseFnItem() *mir.ConstOperand {
	var def base.DefId
	var args []*ty.Ty
	if p.eat("<") {
		self := p.parseTy()
		p.expect("as")
		tsegs, targs := p.parsePathSegs()
		p.expect(">")
		p.expect("::")
		m := p.ident()
		def = p.w.lookup(tsegs[len(tsegs)-1] + "::" + m)
		args = append([]*ty.Ty{self}, targs[len(targs)-1]...)
		if p.is("::") && p.peekN(1).text == "<" {
			p.next()
			args = append(args, p.parseGenericArgs()...)
		}
	} else {
		segs, sargs := p.parsePathSegs()
		name := segs[len(segs)-1]
		if len(segs) >= 2 {
			if _, ok := p.w.names[segs[len(segs)-2]+"::"+name]; ok {
				name = segs[len(segs)-2] + "::" + name
			}
		}
		var ok bool
		def, ok = p.w.names[name]
		if !ok {
			p.fail("unknown function %q", name)
		}
		if len(segs) >= 2 && segs[len(segs)-2] == "<impl>" {
			return &mir.ConstOperand{Const: mir.ZeroSizedConst(ty.NewFnDef(def, p.implArgs(def)))}
		}
		for _, a := range sargs {
			args = append(args, a...)
		}
	}
	t := ty.NewFnDef(def, p.fillArgs(def, [][]*ty.Ty{args}))
	return &mir.ConstOperand{Const: mir.ZeroSizedConst(t)}
}

// implArgs returns the args of item def of an inherent impl given the
// impl self type of the last `<impl T>` segment: the impl's parameters
// bound by matching T against the impl's declared self type.
func (p *mirParser) implArgs(def base.DefId) ty.GenericArgs {
	impl := p.w.tcx.Parent(def)
	g := p.w.tcx.GenericsOf(impl)
	bound := make([]*ty.Ty, g.Count())
	var match func(pat, t *ty.Ty)
	match = func(pat, t *ty.Ty) {
		if pat.Kind() == ty.Param {
			bound[pat.ParamTy().Index] = t
			return
		}
		if pat.Kind() == ty.Adt && t.Kind() == ty.Adt && pat.AdtDef() == t.AdtDef() {
			for i := range pat.Args().Len() {
				match(pat.Args().TypeAt(i), t.Args().TypeAt(i))
			}
		}
	}
	match(p.w.typeOf[impl], p.implSelf)
	for i, b := range bound {
		if b == nil {
			p.fail("impl parameter %d of %v not bound by %v", i, def, p.implSelf)
		}
	}
	return ty.NewArgsFromTys(bound...)
}

func (p *mirParser) parseConst() *mir.ConstOperand {
	neg := p.eat("-")
	t := p.peek()
	switch {
	case t.kind == tNum:
		p.next()
		return p.numConst(t.text, neg)
	case t.kind == tChar:
		p.next()
		return &mir.ConstOperand{Const: mir.ScalarConst(mir.ScalarFromInt(ty.ScalarIntFromChar(rune(t.text[0]))), ty.Types.Char)}
	case p.eat("true"):
		return &mir.ConstOperand{Const: mir.BoolConst(true)}
	case p.eat("false"):
		return &mir.ConstOperand{Const: mir.BoolConst(false)}
	case p.is("(") && p.peekN(1).text == ")":
		p.next()
		p.next()
		return &mir.ConstOperand{Const: mir.ZeroSizedConst(ty.Types.Unit)}
	case t.kind == tIdent:
		save := p.pos
		segs, sargs := p.parsePathSegs()
		if p.eat("[") {
			n := p.number()
			p.expect("]")
			if segs[len(segs)-1] != "promoted" {
				p.fail("expected promoted")
			}
			def := p.w.lookup(segs[len(segs)-2])
			return &mir.ConstOperand{Const: mir.UnevaluatedOf(mir.UnevaluatedConst{Def: def, Args: p.w.tcx.IdentityArgs(def), Promoted: mir.SomePromoted(mir.Promoted(n))}, p.promotedTy)}
		}
		name := segs[len(segs)-1]
		if t, isPrim := primTys[segs[0]]; isPrim && len(segs) == 2 && t.IsIntegral() && (name == "MIN" || name == "MAX") {
			size := uint(intSize(t))
			v := base.Uint128{Hi: ^uint64(0), Lo: ^uint64(0)}.Truncate(size * 8)
			switch {
			case t.IsSigned() && name == "MAX":
				v = v.Shr(1)
			case t.IsSigned():
				v = base.U128From64(1).Shl(size*8 - 1)
			case name == "MIN":
				v = base.Uint128{}
			}
			return &mir.ConstOperand{Const: mir.ScalarConst(mir.ScalarFromUint(v, uint8(size)), t)}
		}
		def, ok := p.w.names[name]
		if ok && len(segs) >= 2 && segs[len(segs)-2] == "<impl>" && p.w.tcx.DefKind(def) == base.DefAssocConst {
			args := p.implArgs(def)
			return &mir.ConstOperand{Const: mir.UnevaluatedOf(mir.UnevaluatedConst{Def: def, Args: args}, p.w.tcx.TypeOfInstantiated(def, args))}
		}
		if ok && p.w.tcx.DefKind(def) == base.DefConst {
			args := p.fillArgs(def, sargs)
			return &mir.ConstOperand{Const: mir.UnevaluatedOf(mir.UnevaluatedConst{Def: def, Args: args}, p.w.tcx.TypeOfInstantiated(def, args))}
		}
		if ok && p.w.adts[def] != nil && len(p.w.adts[def].Variants) == 1 && len(p.w.adts[def].Variants[0].Fields) == 0 {
			return &mir.ConstOperand{Const: mir.ZeroSizedConst(ty.NewAdt(p.w.adts[def], p.fillArgs(def, sargs)))}
		}
		p.pos = save
		return p.parseFnItem()
	}
	p.fail("unsupported constant")
	return nil
}

// numConst parses a suffixed integer literal.
func (p *mirParser) numConst(text string, neg bool) *mir.ConstOperand {
	text = strings.ReplaceAll(text, "_", "")
	i := strings.IndexFunc(text, func(r rune) bool { return r == 'i' || r == 'u' || r == 'f' })
	if i < 0 {
		p.fail("integer constant without suffix: %s", text)
	}
	digits, suffix := text[:i], text[i:]
	t, ok := primTys[suffix]
	if !ok {
		p.fail("bad suffix %q", suffix)
	}
	size := uint8(intSize(t))
	if t.IsFloatingPoint() {
		p.fail("float constants are not supported")
	}
	v, err := strconv.ParseUint(digits, 10, 64)
	if err != nil {
		p.fail("bad number %q", digits)
	}
	u := base.U128From64(v)
	if neg {
		u = base.U128FromI64(-int64(v))
	}
	return &mir.ConstOperand{Const: mir.ScalarConst(mir.ScalarFromUint(u.Truncate(uint(size)*8), size), t)}
}

func intSize(t *ty.Ty) int {
	switch t {
	case ty.Types.I8, ty.Types.U8:
		return 1
	case ty.Types.I16, ty.Types.U16:
		return 2
	case ty.Types.I32, ty.Types.U32, ty.Types.F32:
		return 4
	case ty.Types.I128, ty.Types.U128:
		return 16
	}
	return 8
}

// ---------------------------------------------------------------------------
// Statements and rvalues

var skippedStatements = map[string]bool{
	"FakeRead": true, "PlaceMention": true, "Retag": true, "AscribeUserType": true,
	"Coverage": true, "BackwardIncompatibleDropHint": true,
}

// parseStatement parses one statement; ok is false for statements this
// MIR does not model.
func (p *mirParser) parseStatement() (mir.Statement, bool) {
	var si mir.SourceInfo
	t := p.peek()
	switch {
	case skippedStatements[t.text]:
		p.skipToSemi()
		return mir.Statement{}, false
	case p.eat("StorageLive"):
		p.expect("(")
		l := p.local()
		p.expect(")")
		return mir.NewStorageLive(si, l), true
	case p.eat("StorageDead"):
		p.expect("(")
		l := p.local()
		p.expect(")")
		return mir.NewStorageDead(si, l), true
	case p.eat("nop"):
		return mir.NewNop(si), true
	case p.eat("ConstEvalCounter"):
		return mir.Statement{SourceInfo: si, Kind: mir.StmtConstEvalCounter}, true
	case p.is("discriminant") && p.peekN(1).text == "(":
		p.next()
		p.next()
		pl := p.parsePlace()
		p.expect(")")
		p.expect("=")
		return mir.NewSetDiscriminant(si, pl, mir.VariantIdx(p.number())), true
	case p.eat("assume"):
		p.expect("(")
		op := p.parseOperand()
		p.expect(")")
		return mir.Statement{SourceInfo: si, Kind: mir.StmtIntrinsic, Intrinsic: &mir.NonDivergingIntrinsic{Kind: mir.IntrinsicAssume, Src: op}}, true
	case p.eat("copy_nonoverlapping"):
		p.expect("(")
		p.expect("dst")
		p.expect("=")
		dst := p.parseOperand()
		p.expect(",")
		p.expect("src")
		p.expect("=")
		src := p.parseOperand()
		p.expect(",")
		p.expect("count")
		p.expect("=")
		cnt := p.parseOperand()
		p.expect(")")
		return mir.Statement{SourceInfo: si, Kind: mir.StmtIntrinsic, Intrinsic: &mir.NonDivergingIntrinsic{Kind: mir.IntrinsicCopyNonOverlapping, Src: src, Dst: dst, Count: cnt}}, true
	}
	pl := p.parsePlace()
	p.expect("=")
	if p.is("&") && p.peekN(1).text == "fake" {
		p.skipToSemi()
		return mir.Statement{}, false
	}
	p.destTy = mirutil.PlaceTyOf(p.w.tcx, p.decls(), pl).Ty
	return mir.NewAssign(si, pl, p.parseRvalue()), true
}

func (p *mirParser) skipToSemi() {
	depth := 0
	for {
		switch p.peek().text {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			depth--
		case ";":
			if depth == 0 {
				return
			}
		}
		p.next()
	}
}

var binOps = func() map[string]mir.BinOp {
	m := map[string]mir.BinOp{}
	for o := mir.BinAdd; o <= mir.BinOffset; o++ {
		m[o.Name()] = o
	}
	return m
}()

var unOps = map[string]mir.UnOp{"Not": mir.UnNot, "Neg": mir.UnNeg, "PtrMetadata": mir.UnPtrMetadata}

var castKinds = func() map[string]mir.CastKindTag {
	m := map[string]mir.CastKindTag{}
	for k := mir.CastPointerExposeProvenance; k <= mir.CastSubtype; k++ {
		m[k.Name()] = k
	}
	return m
}()

var coercionKinds = map[string]ty.PointerCoercionKind{
	"ReifyFnPointer": ty.ReifyFnPointer, "UnsafeFnPointer": ty.UnsafeFnPointer, "ClosureFnPointer": ty.ClosureFnPointer,
	"MutToConstPointer": ty.MutToConstPointer, "ArrayToPointer": ty.ArrayToPointer, "Unsize": ty.Unsize,
}

func (p *mirParser) parseRvalue() mir.Rvalue {
	t := p.peek()
	switch {
	case p.eat("&"):
		if p.eat("raw") {
			k := mir.RawPtrMut
			if p.eat("const") {
				k = mir.RawPtrConst
				if p.is("(") && p.peekN(1).text == "fake" {
					p.next()
					p.next()
					p.expect(")")
					k = mir.RawPtrFakeForPtrMetadata
				}
			} else {
				p.expect("mut")
			}
			return &mir.RawPtr{Kind: k, Place: p.parsePlace()}
		}
		k := mir.BorrowShared
		if p.eat("mut") {
			k = mir.BorrowMut
		}
		return &mir.Ref{Kind: k, Place: p.parsePlace()}
	case p.eat("deref_copy"):
		return &mir.CopyForDeref{Place: p.parsePlace()}
	case p.eat("no_retag"):
		return &mir.Use{Operand: p.parseOperand(), NoRetag: true}
	case p.eat("["):
		if p.eat("]") {
			if p.destTy == nil || p.destTy.Kind() != ty.Array {
				p.fail("empty array aggregate needs an array destination")
			}
			return &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggArray, Ty: p.destTy.Elem()}}
		}
		first := p.parseOperand()
		if p.eat(";") {
			n := p.number()
			p.expect("]")
			return &mir.Repeat{Operand: first, Count: ty.NewUsizeConst(n)}
		}
		ops := []mir.Operand{first}
		for p.eat(",") {
			ops = append(ops, p.parseOperand())
		}
		p.expect("]")
		et := mirutil.OperandTy(p.w.tcx, p.decls(), &first)
		return &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggArray, Ty: et}, Operands: ops}
	case p.eat("("):
		var ops []mir.Operand
		for !p.eat(")") {
			ops = append(ops, p.parseOperand())
			if !p.eat(",") {
				p.expect(")")
				break
			}
		}
		return &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggTuple}, Operands: ops}
	case p.eat("*"):
		m := ty.Immut
		if p.eat("mut") {
			m = ty.Mut
		} else {
			p.expect("const")
		}
		pt := p.parseTy()
		p.expect("from")
		p.expect("(")
		a := p.parseOperand()
		p.expect(",")
		b := p.parseOperand()
		p.expect(")")
		return &mir.Aggregate{Kind: &mir.AggregateKind{Kind: mir.AggRawPtr, Ty: pt, Mutbl: m}, Operands: []mir.Operand{a, b}}
	case t.kind == tIdent && p.peekN(1).text == "(":
		if op, ok := binOps[t.text]; ok {
			p.next()
			p.next()
			a := p.parseOperand()
			p.expect(",")
			b := p.parseOperand()
			p.expect(")")
			return &mir.BinaryOp{Op: op, Lhs: a, Rhs: b}
		}
		if op, ok := unOps[t.text]; ok {
			p.next()
			p.next()
			a := p.parseOperand()
			p.expect(")")
			return &mir.UnaryOp{Op: op, Operand: a}
		}
		if t.text == "discriminant" {
			p.next()
			p.next()
			pl := p.parsePlace()
			p.expect(")")
			return &mir.Discriminant{Place: pl}
		}
	}
	if t.kind == tIdent && t.text != "copy" && t.text != "move" && t.text != "const" {
		if rv := p.tryParseAdtAggregate(); rv != nil {
			return rv
		}
	}
	op := p.parseOperand()
	if p.eat("as") {
		ct := p.parseTy()
		p.expect("(")
		kname := p.ident()
		var kind mir.CastKind
		if kname == "PointerCoercion" {
			p.expect("(")
			cname := p.ident()
			c := ty.PointerCoercion{Kind: coercionKinds[cname]}
			if p.eat("(") {
				if p.ident() == "Unsafe" {
					c.Safety = ty.Unsafe
				}
				p.expect(")")
			}
			p.expect(",")
			src := mir.CoercionAsCast
			if p.ident() == "Implicit" {
				src = mir.CoercionImplicit
			}
			p.expect(")")
			kind = mir.PointerCoercionCast(c, src)
		} else {
			k, ok := castKinds[kname]
			if !ok {
				p.fail("unknown cast kind %q", kname)
			}
			kind = mir.SimpleCast(k)
		}
		p.expect(")")
		return &mir.Cast{Kind: kind, Operand: op, Ty: ct}
	}
	return &mir.Use{Operand: op}
}

// tryParseAdtAggregate parses `Foo { a: op }`, `Foo(op)`, `E::V(op)`,
// `E::<T>::V` if the path names a struct or variant; otherwise it
// restores the position and returns nil.
func (p *mirParser) tryParseAdtAggregate() mir.Rvalue {
	save := p.pos
	segs, sargs := p.parsePathSegs()
	name := segs[len(segs)-1]
	var adt *ty.AdtDef
	vidx := -1
	if d, ok := p.w.names[name]; ok && p.w.adts[d] != nil && !p.w.adts[d].IsEnum() {
		adt, vidx = p.w.adts[d], 0
	} else if len(segs) >= 2 {
		if d, ok := p.w.names[segs[len(segs)-2]]; ok && p.w.adts[d] != nil && p.w.adts[d].IsEnum() {
			adt = p.w.adts[d]
			for i, v := range adt.Variants {
				if v.Name == name {
					vidx = i
				}
			}
		}
	}
	if adt == nil || vidx < 0 {
		p.pos = save
		return nil
	}
	args := p.fillArgs(adt.Did, sargs)
	v := adt.Variant(vidx)
	k := &mir.AggregateKind{Kind: mir.AggAdt, Def: adt.Did, Variant: mir.VariantIdx(vidx), Args: args, ActiveField: mir.NoField}
	var ops []mir.Operand
	switch {
	case p.eat("{"):
		ops = make([]mir.Operand, len(v.Fields))
		for !p.eat("}") {
			fname := p.ident()
			p.expect(":")
			fi, ok := v.FieldIndex(fname)
			if !ok {
				p.fail("no field %q", fname)
			}
			op := p.parseOperand()
			if adt.IsUnion() {
				k.ActiveField = mir.FieldIdx(fi)
				ops = []mir.Operand{op}
			} else {
				ops[fi] = op
			}
			if !p.eat(",") {
				p.expect("}")
				break
			}
		}
	case p.eat("("):
		for !p.eat(")") {
			ops = append(ops, p.parseOperand())
			if !p.eat(",") {
				p.expect(")")
				break
			}
		}
	}
	return &mir.Aggregate{Kind: k, Operands: ops}
}

// ---------------------------------------------------------------------------
// Terminators

var terminatorHeads = map[string]bool{
	"goto": true, "return": true, "unreachable": true, "resume": true, "terminate": true, "drop": true,
	"switchInt": true, "assert": true, "falseEdge": true, "falseUnwind": true, "coroutine_drop": true, "tailcall": true,
}

// isTerminatorStart reports whether the item at the cursor is a
// terminator: a terminator keyword, or an assignment followed by `->`
// (a call or yield).
func (p *mirParser) isTerminatorStart() bool {
	t := p.peek()
	if t.kind == tIdent && terminatorHeads[t.text] && (t.text != "drop" || p.peekN(1).text == "(") {
		return true
	}
	depth := 0
	// fnGroups holds the depths of open `fn(` parameter lists: the `->`
	// after one is a fn pointer's return type, not a terminator's
	// targets.
	var fnGroups []int
	fnRet := false
	for i := p.pos; i < len(p.toks); i++ {
		tok := p.toks[i]
		ret := false
		switch tok.text {
		case "(", "[", "{":
			if tok.text == "(" && i > 0 && p.toks[i-1].kind == tIdent && p.toks[i-1].text == "fn" {
				fnGroups = append(fnGroups, depth)
			}
			depth++
		case ")", "]", "}":
			depth--
			if n := len(fnGroups); n > 0 && fnGroups[n-1] == depth {
				fnGroups = fnGroups[:n-1]
				ret = true
			}
		case ";":
			if depth == 0 {
				return false
			}
		case "->":
			if depth == 0 && !fnRet {
				return true
			}
		}
		fnRet = ret
		if p.toks[i].kind == tEOF {
			return false
		}
	}
	return false
}

// targets parses `-> bb1`, `-> unwind ...` or `-> [label: bbN, ...,
// unwind ...]`, returning the labelled targets and the unwind action.
func (p *mirParser) targets() (labels []string, blocks []mir.BasicBlock, unwind mir.UnwindAction) {
	unwind = mir.UnwindActionContinue
	if !p.eat("->") {
		return
	}
	one := func() bool {
		if p.is("unwind") && p.peekN(1).text != ":" {
			p.next()
			switch {
			case p.eat("continue"):
				unwind = mir.UnwindActionContinue
			case p.eat("unreachable"):
				unwind = mir.UnwindActionUnreachable
			case p.eat("terminate"):
				p.expect("(")
				r := mir.TerminateInCleanup
				if p.ident() == "abi" {
					r = mir.TerminateAbi
				}
				p.expect(")")
				unwind = mir.UnwindActionTerminate(r)
			default:
				p.fail("bad unwind action")
			}
			return true
		}
		return false
	}
	if p.eat("[") {
		for !p.eat("]") {
			if !one() {
				var label string
				if p.peek().kind == tNum {
					label = p.next().text
				} else {
					label = p.ident()
				}
				p.expect(":")
				labels = append(labels, label)
				blocks = append(blocks, p.block())
			}
			if !p.eat(",") {
				p.expect("]")
				break
			}
		}
		return
	}
	if one() {
		return
	}
	labels, blocks = []string{""}, []mir.BasicBlock{p.block()}
	return
}

// split separates the targets into normal successors and a cleanup
// unwind target.
func splitTargets(labels []string, blocks []mir.BasicBlock, unwind mir.UnwindAction) (map[string]mir.BasicBlock, mir.UnwindAction) {
	m := map[string]mir.BasicBlock{}
	for i, l := range labels {
		if l == "unwind" {
			unwind = mir.UnwindActionCleanup(blocks[i])
			continue
		}
		m[l] = blocks[i]
	}
	return m, unwind
}

func targetOr(m map[string]mir.BasicBlock, label string) mir.BasicBlock {
	if b, ok := m[label]; ok {
		return b
	}
	return mir.NoBlock
}

var assertMessages = []struct {
	prefix string
	kind   mir.AssertKindTag
	op     mir.BinOp
}{
	{"index out of bounds", mir.AssertBoundsCheck, 0},
	{"attempt to negate", mir.AssertOverflowNeg, 0},
	{"attempt to divide `{}` by zero", mir.AssertDivisionByZero, 0},
	{"attempt to calculate the remainder of `{}` with a divisor of zero", mir.AssertRemainderByZero, 0},
	{"attempt to compute `{} + {}`", mir.AssertOverflow, mir.BinAdd},
	{"attempt to compute `{} - {}`", mir.AssertOverflow, mir.BinSub},
	{"attempt to compute `{} * {}`", mir.AssertOverflow, mir.BinMul},
	{"attempt to compute `{} / {}`", mir.AssertOverflow, mir.BinDiv},
	{"attempt to compute the remainder of", mir.AssertOverflow, mir.BinRem},
	{"attempt to shift right", mir.AssertOverflow, mir.BinShr},
	{"attempt to shift left", mir.AssertOverflow, mir.BinShl},
	{"misaligned pointer dereference", mir.AssertMisalignedPointerDereference, 0},
	{"null pointer dereference", mir.AssertNullPointerDereference, 0},
}

// resumedMessages maps the messages of the ResumedAfter* asserts to their
// kind and coroutine kind.
var resumedMessages = func() map[string]mir.AssertKind {
	m := map[string]mir.AssertKind{}
	var kinds []ty.CoroutineKind
	for _, d := range []ty.CoroutineDesugaring{ty.DesugarAsync, ty.DesugarGen, ty.DesugarAsyncGen} {
		for _, s := range []ty.CoroutineSource{ty.SourceBlock, ty.SourceClosure, ty.SourceFn} {
			kinds = append(kinds, ty.CoroutineKind{Tag: ty.DesugaredCoroutine, Desugaring: d, Source: s})
		}
	}
	kinds = append(kinds, ty.CoroutineKind{Tag: ty.PlainCoroutine, Movability: ty.Movable})
	for _, k := range kinds {
		for _, a := range []mir.AssertKindTag{mir.AssertResumedAfterReturn, mir.AssertResumedAfterPanic, mir.AssertResumedAfterDrop} {
			msg := mir.ResumedMessage(a, k)
			if _, dup := m[msg]; !dup {
				m[msg] = mir.AssertKind{Kind: a, Coroutine: k}
			}
		}
	}
	return m
}()

func (p *mirParser) parseTerminator() mir.TerminatorKind {
	switch {
	case p.eat("goto"):
		_, b, _ := p.targets()
		return &mir.Goto{Target: b[0]}
	case p.eat("return"):
		return &mir.Return{}
	case p.eat("unreachable"):
		return &mir.Unreachable{}
	case p.eat("resume"):
		return &mir.UnwindResume{}
	case p.eat("coroutine_drop"):
		return &mir.CoroutineDrop{}
	case p.eat("terminate"):
		p.expect("(")
		r := mir.TerminateInCleanup
		if p.ident() == "abi" {
			r = mir.TerminateAbi
		}
		p.expect(")")
		return &mir.UnwindTerminate{Reason: r}
	case p.eat("falseEdge"), p.eat("falseUnwind"):
		l, b, _ := p.targets()
		m, _ := splitTargets(l, b, mir.UnwindActionContinue)
		return &mir.Goto{Target: m["real"]}
	case p.eat("drop"):
		p.expect("(")
		pl := p.parsePlace()
		p.expect(")")
		m, u := splitTargets(p.targets())
		return &mir.Drop{Place: pl, Target: m["return"], Unwind: u, Drop: targetOr(m, "drop")}
	case p.eat("switchInt"):
		p.expect("(")
		op := p.parseOperand()
		p.expect(")")
		labels, blocks, _ := p.targets()
		var vals []base.Uint128
		var tgts []mir.BasicBlock
		other := mir.NoBlock
		for i, l := range labels {
			if l == "otherwise" {
				other = blocks[i]
				continue
			}
			v, err := strconv.ParseUint(l, 10, 64)
			if err != nil {
				p.fail("bad switch value %q", l)
			}
			vals = append(vals, base.U128From64(v))
			tgts = append(tgts, blocks[i])
		}
		return &mir.SwitchInt{Discr: op, Targets: mir.NewSwitchTargets(vals, tgts, other)}
	case p.eat("assert"):
		p.expect("(")
		expected := !p.eat("!")
		cond := p.parseOperand()
		p.expect(",")
		msg := p.next().text
		if rk, ok := resumedMessages[msg]; ok {
			p.expect(")")
			m, u := splitTargets(p.targets())
			return &mir.Assert{Cond: cond, Expected: expected, Msg: &rk, Target: m["success"], Unwind: u}
		}
		ak := &mir.AssertKind{}
		found := false
		for _, m := range assertMessages {
			if strings.HasPrefix(msg, m.prefix) {
				ak.Kind, ak.Op, found = m.kind, m.op, true
				break
			}
		}
		if !found {
			p.fail("unknown assert message %q", msg)
		}
		var ops []mir.Operand
		for p.eat(",") {
			ops = append(ops, p.parseOperand())
		}
		if ak.Kind == mir.AssertOverflow && (ak.Op == mir.BinShl || ak.Op == mir.BinShr) {
			ops = append([]mir.Operand{{}}, ops...)
		}
		if len(ops) > 0 {
			ak.A = ops[0]
		}
		if len(ops) > 1 {
			ak.B = ops[1]
		}
		p.expect(")")
		m, u := splitTargets(p.targets())
		return &mir.Assert{Cond: cond, Expected: expected, Msg: ak, Target: m["success"], Unwind: u}
	}
	dest := p.parsePlace()
	p.expect("=")
	if p.is("yield") && p.peekN(1).text == "(" {
		p.next()
		p.next()
		v := p.parseOperand()
		p.expect(")")
		m, _ := splitTargets(p.targets())
		return &mir.Yield{Value: v, Resume: m["resume"], ResumeArg: dest, Drop: targetOr(m, "drop")}
	}
	fn := p.parseOperand()
	p.expect("(")
	var args []mir.Spanned[mir.Operand]
	for !p.eat(")") {
		args = append(args, mir.Spanned[mir.Operand]{Node: p.parseOperand()})
		if !p.eat(",") {
			p.expect(")")
			break
		}
	}
	m, u := splitTargets(p.targets())
	return &mir.Call{Func: fn, Args: args, Destination: dest, Target: targetOr(m, "return"), Unwind: u, CallSource: mir.CallNormal}
}

// ---------------------------------------------------------------------------
// Entry points

// parseMir parses the bodies in src.
func (w *world) parseMir(src string) []*mir.Body {
	p := newMirParser(w, src)
	p.promotedTy = w.promotedTy
	if p.promotedTy == nil {
		p.promotedTy = ty.NewImmRef(ty.Types.I32)
	}
	return p.parseBodies()
}

// parseMirBody parses a single body.
func (w *world) parseMirBody(src string) *mir.Body {
	bs := w.parseMir(src)
	if len(bs) != 1 {
		w.t.Fatalf("mirtext: expected one body, got %d", len(bs))
	}
	return bs[0]
}

// printMir prints b normalized for comparison.
func (w *world) printMir(b *mir.Body) string {
	return normalizeCoroutineSpans(mir.NormalizeForDiff(mirutil.PrintBody(w.tcx, b)))
}

// normCoroutineSpan matches the location part of coroutine-like types:
// rustc prints source spans, gorustc the defining path.
var normCoroutineSpan = regexp.MustCompile(`\{((?:static )?(?:coroutine|async block|async closure body|async closure|gen block|async gen block|gen closure body|async gen closure body))@(?:[^{}]|\{[^{}]*\})*\}`)

// normalizeCoroutineSpans drops the location of coroutine-like types
// (applied to both sides of every comparison, after NormalizeForDiff).
func normalizeCoroutineSpans(s string) string { return normCoroutineSpan.ReplaceAllString(s, "{$1}") }
