package mangle

// A compact description language for the definitions, types and instances
// the differential test mangles, and the fake query providers serving it.
//
// Lines (`#` starts a comment):
//
//	crate NAME [local]
//	mod PATH
//	struct PATH<GENERICS> [BODY]          BODY: `;` | `(T, ..)` | `{ f: T, .. }`
//	enum PATH<GENERICS> { V, V(T), V { f: T } }
//	union PATH { f: T, .. }
//	trait PATH<GENERICS> [: SUPER + ..] [@auto]
//	fn PATH<GENERICS> [@inline|@inline_never|@inline_always|@no_mangle|
//	                   @export_name=S|@link_name=S|@foreign|@internal|@track_caller]
//	type PATH<GENERICS>                   (associated type)
//	static PATH [@...]                    (also for nested statics)
//	foreign PATH                          (extern type)
//	closure PATH [kind=K]                 K: async-closure async-fn async-block
//	                                         gen-block coroutine coroutine-closure
//	synthetic PATH
//	impl PATH<GENERICS> = SELF [: TRAIT<ARGS>]
//	inst [TAG] PATH[<ARGS>]
//
// PATH is a verbose def path: `crate::a::b`, with `name#N` for a
// disambiguated name and `{impl#N}`, `{closure#N}`, `{constructor#0}`,
// `{extern#N}`, `{synthetic#N}`, `{nested#N}` components. Missing
// intermediate named components are created as modules. GENERICS are
// `T`, `T = DEFAULT`, `const N: TY`; traits get an implicit `Self`.
// Associated items, closures, ctors and variants take their parent's
// generics. ARGS are the full generic arguments of the def; for closures,
// coroutines and coroutine-closures only the parent's arguments, with
// `| KIND_TY` optionally giving the coroutine kind type (the remaining
// synthetic arguments are `()`).
//
// Types: primitives, `!`, `()`, tuples, `[T]`, `[T; C]`, `&T`, `&mut T`,
// `*const T`, `*mut T`, `[unsafe] [extern "abi"] fn(T, ..[, ...]) [-> T]`,
// `dyn TRAIT<ARGS, Name = T> + AUTO`, `pat(T is LO..=HI | !null | ..)`,
// parameter names, and paths with ARGS (ADTs, closures, fn items,
// associated types as projections, foreign types). Consts: integers,
// `true`/`false`, char and string literals, `[..]`, `(..)`, `&C`, ADT
// values `P { f: C }` / `P(C)` / `P`, and const parameter names.
//
// TAGs: vtable reify reify_fnptr reify_vtable fnptr once clone drop
// virtual tls by_move by_ref futuredrop intrinsic.

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/ty"
)

// ---------------------------------------------------------------- lexer

type tokKind uint8

const (
	tEOF tokKind = iota
	tIdent
	tComp // {impl#3}
	tPunct
	tNum
	tChar
	tStr
)

type token struct {
	kind tokKind
	text string
}

func lex(s string) ([]token, error) {
	var toks []token
	i := 0
	for i < len(s) {
		c := s[i]
		switch {
		case c == ' ' || c == '\t':
			i++
		case c == '{':
			// `{name#N}` path component?
			j := i + 1
			for j < len(s) && (s[j] == '_' || 'a' <= s[j] && s[j] <= 'z') {
				j++
			}
			if j > i+1 && j < len(s) && s[j] == '#' {
				k := j + 1
				for k < len(s) && '0' <= s[k] && s[k] <= '9' {
					k++
				}
				if k > j+1 && k < len(s) && s[k] == '}' {
					toks = append(toks, token{tComp, s[i : k+1]})
					i = k + 1
					continue
				}
			}
			toks = append(toks, token{tPunct, "{"})
			i++
		case c == '\'':
			j := i + 1
			for j < len(s) && s[j] != '\'' {
				if s[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(s) {
				return nil, fmt.Errorf("unterminated char literal")
			}
			toks = append(toks, token{tChar, s[i+1 : j]})
			i = j + 1
		case c == '"':
			j := i + 1
			for j < len(s) && s[j] != '"' {
				if s[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(s) {
				return nil, fmt.Errorf("unterminated string literal")
			}
			toks = append(toks, token{tStr, s[i+1 : j]})
			i = j + 1
		case '0' <= c && c <= '9':
			j := i
			for j < len(s) && (s[j] == '_' || s[j] == 'x' || '0' <= s[j] && s[j] <= '9' || 'a' <= s[j] && s[j] <= 'f' || 'A' <= s[j] && s[j] <= 'F') {
				j++
			}
			toks = append(toks, token{tNum, strings.ReplaceAll(s[i:j], "_", "")})
			i = j
		default:
			r, n := utf8.DecodeRuneInString(s[i:])
			if r == '_' || unicode.IsLetter(r) {
				j := i + n
				for j < len(s) {
					r, n := utf8.DecodeRuneInString(s[j:])
					if r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
						break
					}
					j += n
				}
				if j < len(s) && s[j] == '#' {
					k := j + 1
					for k < len(s) && '0' <= s[k] && s[k] <= '9' {
						k++
					}
					j = k
				}
				toks = append(toks, token{tIdent, s[i:j]})
				i = j
				continue
			}
			for _, p := range []string{"...", "..=", "::", "->", "<", ">", "(", ")", "[", "]", ",", ";", ":", "=", "&", "*", "!", "+", "|", "-", "}", "@"} {
				if strings.HasPrefix(s[i:], p) {
					toks = append(toks, token{tPunct, p})
					i += len(p)
					goto next
				}
			}
			return nil, fmt.Errorf("unexpected character %q", r)
		next:
		}
	}
	return toks, nil
}

// ---------------------------------------------------------------- definitions

type paramDecl struct {
	name    string
	isConst bool
	tyToks  []token // const param type
	defToks []token // default
	def     base.DefId
	cty     *ty.Ty
}

type fieldDecl struct {
	name string
	toks []token
	def  base.DefId
}

type variantDecl struct {
	name     string
	def      base.DefId
	ctor     base.DefId
	hasCtor  bool
	ctorKind base.CtorKind
	fields   []fieldDecl
	tys      []*ty.Ty
}

type defInfo struct {
	def      base.DefId
	kind     base.DefKind
	keyword  string
	params   []paramDecl
	generics *ty.Generics
	variants []variantDecl
	adt      *ty.AdtDef
	auto     bool
	supers   []string
	ck       ty.CoroutineKind
	synth    int
	attrs    middle.CodegenFnAttrs
	selfToks []token
	trToks   []token
	line     int
}

type harness struct {
	tcx       *middle.Ctxt
	graph     *session.Graph
	crates    map[string]base.CrateNum
	local     base.CrateNum
	defs      map[string]base.DefId
	info      map[base.DefId]*defInfo
	order     []*defInfo
	typeOf    map[base.DefId]*ty.Ty
	ctDefault map[base.DefId]*ty.Const
	header    map[base.DefId]*ty.ImplTraitHeader
	insts     []instCase
	// opts are the session options of the compilation (the final
	// artifact's kind and opt-level).
	opts session.Options
}

type instCase struct {
	line int
	src  string
	inst ty.Instance
}

func newHarness() *harness {
	h := &harness{
		graph:     &session.Graph{},
		crates:    map[string]base.CrateNum{},
		defs:      map[string]base.DefId{},
		info:      map[base.DefId]*defInfo{},
		typeOf:    map[base.DefId]*ty.Ty{},
		ctDefault: map[base.DefId]*ty.Const{},
		header:    map[base.DefId]*ty.ImplTraitHeader{},
		opts:      session.Options{Kind: session.CrateRlib},
	}
	return h
}

// parse reads a description. stableIDs gives the crates' StableIDs by name.
func (h *harness) parse(src string, stableIDs map[string]uint64) error {
	lines := strings.Split(src, "\n")
	type pending struct {
		line int
		toks []token
	}
	var decls, insts []pending
	for i, l := range lines {
		if j := strings.Index(l, "#"); j >= 0 {
			// `#` inside components and names is preceded by a letter or
			// `{`-component; comments start a line or follow a space.
			if j == 0 || l[j-1] == ' ' || l[j-1] == '\t' {
				l = l[:j]
			}
		}
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		toks, err := lex(l)
		if err != nil {
			return fmt.Errorf("line %d: %v", i+1, err)
		}
		switch toks[0].text {
		case "crate":
			name := toks[1].text
			n := base.CrateNum(len(h.graph.Crates))
			h.graph.Crates = append(h.graph.Crates, &session.Crate{Num: n, Name: name, StableID: stableIDs[name], Types: []session.CrateType{session.CrateRlib}})
			h.crates[name] = n
			if len(toks) > 2 && toks[2].text == "local" {
				h.local = n
			}
		case "inst":
			insts = append(insts, pending{i + 1, toks})
		default:
			decls = append(decls, pending{i + 1, toks})
		}
	}
	h.graph.Root = h.local
	h.tcx = middle.New(&session.Session{Graph: h.graph, Opts: h.opts})
	for n := range h.graph.Crates {
		root := h.tcx.CreateCrateRoot(base.CrateNum(n), base.Span{})
		h.defs[h.graph.Crates[n].Name] = root
		h.info[root] = &defInfo{def: root, kind: base.DefMod, keyword: "mod"}
	}
	h.provide()
	for _, d := range decls {
		if err := h.declare(d.line, d.toks); err != nil {
			return fmt.Errorf("line %d: %v", d.line, err)
		}
	}
	for _, phase := range []func(*defInfo) error{h.complete, h.completeConstTys, h.completeDefaults, h.completeRest} {
		for _, di := range h.order {
			if err := phase(di); err != nil {
				return fmt.Errorf("line %d: %v", di.line, err)
			}
		}
	}
	for _, in := range insts {
		ic, err := h.parseInst(in.toks)
		if err != nil {
			return fmt.Errorf("line %d: %v", in.line, err)
		}
		ic.line = in.line
		ic.src = strings.TrimSpace(lines[in.line-1])
		h.insts = append(h.insts, ic)
	}
	return nil
}

var compKinds = map[string]ty.DefPathDataKind{
	"impl": ty.DPImpl, "closure": ty.DPClosure, "constructor": ty.DPCtor, "constant": ty.DPAnonConst,
	"opaque": ty.DPOpaqueTy, "synthetic": ty.DPSyntheticCoroutineBody, "nested": ty.DPNestedStatic,
	"extern": ty.DPForeignMod, "global_asm": ty.DPGlobalAsm,
}

// splitComp returns the path data and disambiguator of a component token.
func splitComp(t token, typeNs bool) (ty.DefPathData, uint32, error) {
	if t.kind == tComp {
		inner := t.text[1 : len(t.text)-1]
		i := strings.IndexByte(inner, '#')
		k, ok := compKinds[inner[:i]]
		if !ok {
			return ty.DefPathData{}, 0, fmt.Errorf("unknown component %s", t.text)
		}
		n, _ := strconv.Atoi(inner[i+1:])
		return ty.DefPathData{Kind: k}, uint32(n), nil
	}
	name, dis := t.text, 0
	if i := strings.IndexByte(name, '#'); i >= 0 {
		dis, _ = strconv.Atoi(name[i+1:])
		name = name[:i]
	}
	k := ty.DPValueNs
	if typeNs {
		k = ty.DPTypeNs
	}
	return ty.DefPathData{Kind: k, Name: name}, uint32(dis), nil
}

// canon returns the lookup key of a component.
func canon(t token) string {
	if t.kind == tIdent && strings.HasSuffix(t.text, "#0") {
		return strings.TrimSuffix(t.text, "#0")
	}
	return t.text
}

// pathToks splits a token slice at the path's end: returns the path
// components and the remaining tokens.
func pathToks(toks []token) (comps []token, rest []token) {
	i := 0
	for i < len(toks) && (toks[i].kind == tIdent || toks[i].kind == tComp) {
		comps = append(comps, toks[i])
		i++
		if i < len(toks) && toks[i].text == "::" {
			i++
			continue
		}
		break
	}
	return comps, toks[i:]
}

func joinComps(comps []token) string {
	parts := make([]string, len(comps))
	for i, c := range comps {
		parts[i] = canon(c)
	}
	return strings.Join(parts, "::")
}

var keywordKinds = map[string]base.DefKind{
	"mod": base.DefMod, "struct": base.DefStruct, "enum": base.DefEnum, "union": base.DefUnion,
	"trait": base.DefTrait, "fn": base.DefFn, "type": base.DefAssocTy, "static": base.DefStatic,
	"foreign": base.DefForeignTy, "closure": base.DefClosure, "synthetic": base.DefSyntheticCoroutineBody,
	"impl": base.DefImpl, "const": base.DefConst,
}

func (h *harness) create(parentKey string, comp token, kind base.DefKind) (base.DefId, error) {
	parent, ok := h.defs[parentKey]
	if !ok {
		return base.NoDef, fmt.Errorf("unknown parent %s", parentKey)
	}
	typeNs := false
	switch kind {
	case base.DefMod, base.DefStruct, base.DefEnum, base.DefUnion, base.DefTrait, base.DefAssocTy,
		base.DefForeignTy, base.DefVariant, base.DefTyParam:
		typeNs = true
	}
	data, dis, err := splitComp(comp, typeNs)
	if err != nil {
		return base.NoDef, err
	}
	def := h.tcx.CreateDef(parent, data, middle.DefData{Kind: kind})
	h.tcx.DefData(def).Path.Disambiguator = dis
	key := parentKey + "::" + canon(comp)
	if parentKey == "" {
		key = canon(comp)
	}
	h.defs[key] = def
	return def, nil
}

func (h *harness) declare(line int, toks []token) error {
	kw := toks[0].text
	kind, ok := keywordKinds[kw]
	if !ok {
		return fmt.Errorf("unknown declaration %q", kw)
	}
	comps, rest := pathToks(toks[1:])
	if len(comps) < 2 {
		return fmt.Errorf("bad path")
	}
	// Implicit modules.
	for i := 1; i < len(comps)-1; i++ {
		key := joinComps(comps[:i+1])
		if _, ok := h.defs[key]; !ok {
			k := base.DefMod
			switch {
			case comps[i].kind == tComp && strings.HasPrefix(comps[i].text, "{extern#"):
				k = base.DefForeignMod
			case comps[i].kind != tIdent:
				return fmt.Errorf("undeclared component %s", key)
			}
			def, err := h.create(joinComps(comps[:i]), comps[i], k)
			if err != nil {
				return err
			}
			h.info[def] = &defInfo{def: def, kind: k, keyword: "mod", line: line}
		}
	}
	parentKey := joinComps(comps[:len(comps)-1])
	parentDef := h.defs[parentKey]
	if pi := h.info[parentDef]; pi != nil && (pi.kind == base.DefTrait || pi.kind == base.DefImpl) {
		switch kind {
		case base.DefFn:
			kind = base.DefAssocFn
		case base.DefConst:
			kind = base.DefAssocConst
		}
	}
	def, err := h.create(parentKey, comps[len(comps)-1], kind)
	if err != nil {
		return err
	}
	di := &defInfo{def: def, kind: kind, keyword: kw, line: line}
	h.info[def] = di
	h.order = append(h.order, di)
	if kind == base.DefStatic {
		h.tcx.DefData(def).StaticNested = comps[len(comps)-1].kind == tComp
	}
	if kind == base.DefImpl {
		h.tcx.DefData(def).ImplOfTrait = false
	}

	// Generics.
	if len(rest) > 0 && rest[0].text == "<" {
		var err error
		di.params, rest, err = h.parseParamDecls(di, rest)
		if err != nil {
			return err
		}
	}

	switch kw {
	case "struct", "enum", "union":
		return h.declareAdt(di, rest)
	case "trait":
		if len(rest) > 0 && rest[0].text == ":" {
			rest = rest[1:]
			for len(rest) > 0 && rest[0].text != "@" {
				c, r := pathToks(rest)
				di.supers = append(di.supers, joinComps(c))
				rest = r
				if len(rest) > 0 && rest[0].text == "+" {
					rest = rest[1:]
				}
			}
		}
	case "impl":
		if len(rest) == 0 || rest[0].text != "=" {
			return fmt.Errorf("impl needs `= SELF`")
		}
		rest = rest[1:]
		depth := 0
		for i, t := range rest {
			switch t.text {
			case "<", "(", "[":
				depth++
			case ">", ")", "]":
				depth--
			case ":":
				if depth == 0 {
					di.selfToks, di.trToks = rest[:i], rest[i+1:]
					h.tcx.DefData(def).ImplOfTrait = true
					return nil
				}
			}
		}
		di.selfToks = rest
		return nil
	case "synthetic":
		di.synth = 5
		return nil
	case "closure":
		di.synth = 3
		if len(rest) >= 3 && rest[0].text == "kind" && rest[1].text == "=" {
			k := ""
			for _, t := range rest[2:] {
				k += t.text
			}
			switch k {
			case "async-closure":
				di.ck = ty.CoroutineKind{Tag: ty.DesugaredCoroutine, Desugaring: ty.DesugarAsync, Source: ty.SourceClosure}
				di.synth = 5
			case "async-fn":
				di.ck = ty.CoroutineKind{Tag: ty.DesugaredCoroutine, Desugaring: ty.DesugarAsync, Source: ty.SourceFn}
				di.synth = 5
			case "async-block":
				di.ck = ty.CoroutineKind{Tag: ty.DesugaredCoroutine, Desugaring: ty.DesugarAsync, Source: ty.SourceBlock}
				di.synth = 5
			case "gen-block":
				di.ck = ty.CoroutineKind{Tag: ty.DesugaredCoroutine, Desugaring: ty.DesugarGen, Source: ty.SourceBlock}
				di.synth = 5
			case "coroutine":
				di.ck = ty.CoroutineKind{Tag: ty.PlainCoroutine, Movability: ty.Movable}
				di.synth = 5
			case "coroutine-closure":
				di.synth = 4
			default:
				return fmt.Errorf("unknown closure kind %q", k)
			}
		}
		return nil
	}
	return h.parseAttrs(di, rest)
}

func (h *harness) parseAttrs(di *defInfo, rest []token) error {
	for len(rest) > 0 {
		if rest[0].text != "@" || len(rest) < 2 {
			return fmt.Errorf("unexpected %q", rest[0].text)
		}
		name := rest[1].text
		rest = rest[2:]
		val := ""
		if len(rest) >= 2 && rest[0].text == "=" {
			val = rest[1].text
			rest = rest[2:]
		}
		a := &di.attrs
		switch name {
		case "inline":
			a.Inline = middle.InlineHint
		case "inline_never":
			a.Inline = middle.InlineNever
		case "inline_always":
			a.Inline = middle.InlineAlways
		case "no_mangle":
			a.Flags |= middle.AttrNoMangle
			if a.SymbolName == "" {
				a.SymbolName = h.tcx.ItemName(di.def)
			}
		case "export_name", "link_name":
			a.SymbolName = val
		case "foreign":
			a.Flags |= middle.AttrForeignItem
		case "internal":
			a.Flags |= middle.AttrRustcStdInternalSymbol
		case "track_caller":
			a.Flags |= middle.AttrTrackCaller
		case "auto":
			di.auto = true
		default:
			return fmt.Errorf("unknown attribute @%s", name)
		}
	}
	// Foreign items without #[link_name] use their plain name (rustc's
	// implicit link_name in codegen_fn_attrs).
	a := &di.attrs
	if a.Has(middle.AttrForeignItem) && !a.Has(middle.AttrRustcStdInternalSymbol) && a.SymbolName == "" {
		a.SymbolName = h.tcx.ItemName(di.def)
	}
	return nil
}

func (h *harness) parseParamDecls(di *defInfo, toks []token) ([]paramDecl, []token, error) {
	toks = toks[1:]
	var ps []paramDecl
	for len(toks) > 0 && toks[0].text != ">" {
		var p paramDecl
		if toks[0].text == "const" {
			p.isConst = true
			toks = toks[1:]
		}
		p.name = toks[0].text
		toks = toks[1:]
		take := func() []token {
			depth := 0
			for i, t := range toks {
				switch t.text {
				case "<", "(", "[":
					depth++
				case ")", "]":
					depth--
				case ">":
					if depth == 0 {
						r := toks[:i]
						toks = toks[i:]
						return r
					}
					depth--
				case ",", "=":
					if depth == 0 {
						r := toks[:i]
						toks = toks[i:]
						return r
					}
				}
			}
			r := toks
			toks = nil
			return r
		}
		if p.isConst {
			if toks[0].text != ":" {
				return nil, nil, fmt.Errorf("const param needs a type")
			}
			toks = toks[1:]
			p.tyToks = take()
		}
		if len(toks) > 0 && toks[0].text == "=" {
			toks = toks[1:]
			p.defToks = take()
		}
		if len(toks) > 0 && toks[0].text == "," {
			toks = toks[1:]
		}
		pk := base.DefTyParam
		if p.isConst {
			pk = base.DefConstParam
		}
		def := h.tcx.CreateDef(di.def, ty.DefPathData{Kind: map[bool]ty.DefPathDataKind{false: ty.DPTypeNs, true: ty.DPValueNs}[p.isConst], Name: p.name}, middle.DefData{Kind: pk})
		p.def = def
		ps = append(ps, p)
	}
	if len(toks) == 0 {
		return nil, nil, fmt.Errorf("unterminated generics")
	}
	return ps, toks[1:], nil
}

func (h *harness) declareAdt(di *defInfo, rest []token) error {
	parseFields := func(toks []token, close string) ([]fieldDecl, base.CtorKind, error) {
		var fs []fieldDecl
		named := close == "}"
		for len(toks) > 0 && toks[0].text != close {
			f := fieldDecl{}
			if named {
				f.name = toks[0].text
				if toks[1].text != ":" {
					return nil, 0, fmt.Errorf("field needs a type")
				}
				toks = toks[2:]
			} else {
				f.name = strconv.Itoa(len(fs))
			}
			depth := 0
			i := 0
			for ; i < len(toks); i++ {
				t := toks[i].text
				if depth == 0 && (t == "," || t == close) {
					break
				}
				switch t {
				case "<", "(", "[", "{":
					depth++
				case ">", ")", "]", "}":
					depth--
				}
			}
			f.toks = toks[:i]
			toks = toks[i:]
			if len(toks) > 0 && toks[0].text == "," {
				toks = toks[1:]
			}
			fs = append(fs, f)
		}
		return fs, base.CtorFn, nil
	}
	addVariant := func(parent base.DefId, name string, body []token) ([]token, error) {
		v := variantDecl{name: name, def: parent}
		var err error
		switch {
		case len(body) > 0 && body[0].text == "(":
			end := matching(body, 0)
			v.fields, _, err = parseFields(body[1:end+1], ")")
			v.hasCtor, v.ctorKind = true, base.CtorFn
			body = body[end+1:]
		case len(body) > 0 && body[0].text == "{":
			end := matching(body, 0)
			v.fields, _, err = parseFields(body[1:end+1], "}")
			body = body[end+1:]
		case len(body) > 0 && body[0].text == ";":
			v.hasCtor, v.ctorKind = true, base.CtorConst
			body = body[1:]
		case di.keyword == "enum":
			// A unit variant.
			v.hasCtor, v.ctorKind = true, base.CtorConst
		}
		if err != nil {
			return nil, err
		}
		if v.hasCtor {
			key := h.pathOf(parent)
			v.ctor, err = h.create(key, token{tComp, "{constructor#0}"}, base.DefCtor)
			if err != nil {
				return nil, err
			}
			h.tcx.DefData(v.ctor).CtorKind = v.ctorKind
			h.info[v.ctor] = &defInfo{def: v.ctor, kind: base.DefCtor, keyword: "ctor"}
			h.order = append(h.order, h.info[v.ctor])
		}
		for i := range v.fields {
			f := &v.fields[i]
			f.def, err = h.create(h.pathOf(parent), token{tIdent, f.name}, base.DefField)
			if err != nil {
				return nil, err
			}
		}
		di.variants = append(di.variants, v)
		return body, nil
	}
	var err error
	switch di.keyword {
	case "struct", "union":
		rest, err = addVariant(di.def, h.tcx.ItemName(di.def), rest)
		if err != nil {
			return err
		}
	case "enum":
		if len(rest) == 0 || rest[0].text != "{" {
			return fmt.Errorf("enum needs a body")
		}
		end := matching(rest, 0)
		body := rest[1:end]
		rest = rest[end+1:]
		for len(body) > 0 {
			name := body[0]
			vdef, err := h.create(h.pathOf(di.def), name, base.DefVariant)
			if err != nil {
				return err
			}
			h.info[vdef] = &defInfo{def: vdef, kind: base.DefVariant, keyword: "variant"}
			h.order = append(h.order, h.info[vdef])
			body, err = addVariant(vdef, name.text, body[1:])
			if err != nil {
				return err
			}
			if len(body) > 0 && body[0].text == "," {
				body = body[1:]
			}
		}
	}
	return h.parseAttrs(di, rest)
}

// matching returns the index of the bracket closing toks[i].
func matching(toks []token, i int) int {
	depth := 0
	for j := i; j < len(toks); j++ {
		switch toks[j].text {
		case "(", "[", "{", "<":
			depth++
		case ")", "]", "}", ">":
			depth--
			if depth == 0 {
				return j
			}
		}
	}
	return len(toks) - 1
}

func (h *harness) pathOf(def base.DefId) string {
	for k, v := range h.defs {
		if v == def {
			return k
		}
	}
	panic("pathOf: unknown def")
}

// complete builds generics, defaults, impl headers and ADT defs.
func (h *harness) complete(di *defInfo) error {
	tcx := h.tcx
	parent, _ := tcx.OptParent(di.def)
	var pg *ty.Generics
	switch di.kind {
	case base.DefAssocFn, base.DefAssocTy, base.DefAssocConst:
		pg = h.info[parent].generics
	case base.DefClosure, base.DefSyntheticCoroutineBody:
		// The typeck root: the nearest enclosing item that is not a
		// closure-like body (rustc generics_of for closures).
		for k := h.info[parent].kind; k == base.DefClosure || k == base.DefSyntheticCoroutineBody; k = h.info[parent].kind {
			parent = tcx.Parent(parent)
		}
		pg = h.info[parent].generics
	case base.DefCtor:
		// The ADT: the struct, or the enum above a variant.
		adt := parent
		if h.info[adt].kind == base.DefVariant {
			adt = tcx.Parent(adt)
		}
		pg = h.info[adt].generics
		parent = adt
	case base.DefVariant:
		pg = h.info[parent].generics
	}
	var own []ty.GenericParamDef
	count := 0
	if pg != nil {
		count = pg.Count()
	}
	hasSelf := pg != nil && pg.HasSelf
	if di.kind == base.DefTrait {
		own = append(own, ty.GenericParamDef{Name: "Self", Def: di.def, Index: 0, Kind: ty.TypeParamKind})
		hasSelf = true
	}
	for i := range di.params {
		p := &di.params[i]
		k := ty.TypeParamKind
		if p.isConst {
			k = ty.ConstParamKind
		}
		own = append(own, ty.GenericParamDef{Name: p.name, Def: p.def, Index: uint32(count + len(own)), Kind: k, HasDefault: p.defToks != nil})
	}
	for i := range di.synth {
		own = append(own, ty.GenericParamDef{Name: fmt.Sprintf("synth%d", i), Def: di.def, Index: uint32(count + len(own)), Kind: ty.TypeParamKind})
	}
	pdef := base.NoDef
	if pg != nil {
		pdef = parent
	}
	di.generics = ty.NewGenerics(pdef, count, own, hasSelf)
	if di.generics.ParamDefIdToIndex != nil {
		// Synthetic parameters share the closure's def; keep the map
		// consistent with the declared parameters only.
		delete(di.generics.ParamDefIdToIndex, di.def)
	}
	h.info[di.def] = di

	if di.kind == base.DefStruct || di.kind == base.DefEnum || di.kind == base.DefUnion {
		vs := make([]ty.VariantDef, len(di.variants))
		for i := range di.variants {
			v := &di.variants[i]
			vd := ty.VariantDef{Def: v.def, Name: v.name, HasCtor: v.hasCtor, CtorKind: v.ctorKind, CtorDef: v.ctor}
			if !v.hasCtor {
				vd.CtorDef = base.NoDef
			}
			for _, f := range v.fields {
				vd.Fields = append(vd.Fields, ty.FieldDef{Did: f.def, Name: f.name, Value: base.NoDef})
			}
			vs[i] = vd
		}
		kind := map[base.DefKind]ty.AdtKind{base.DefStruct: ty.AdtStruct, base.DefEnum: ty.AdtEnum, base.DefUnion: ty.AdtUnion}[di.kind]
		if len(vs) == 0 {
			vs = []ty.VariantDef{{Def: di.def, Name: tcx.ItemName(di.def), CtorDef: base.NoDef}}
		}
		di.adt = ty.NewAdtDef(di.def, kind, vs, ty.ReprOptions{}, 0)
	}
	return nil
}

// completeConstTys parses the types of di's const parameters.
func (h *harness) completeConstTys(di *defInfo) error {
	scope := h.scopeOf(di)
	for i := range di.params {
		p := &di.params[i]
		if p.isConst {
			t, rest, err := h.parseType(p.tyToks, scope)
			if err != nil || len(rest) > 0 {
				return fmt.Errorf("const param type: %v", err)
			}
			p.cty = t
		}
	}
	return nil
}

// completeDefaults parses parameter defaults.
func (h *harness) completeDefaults(di *defInfo) error {
	scope := h.scopeOf(di)
	for i := range di.params {
		p := &di.params[i]
		if p.defToks == nil {
			continue
		}
		if p.isConst {
			c, _, err := h.parseConst(p.defToks, p.cty, scope)
			if err != nil {
				return err
			}
			h.ctDefault[p.def] = c
		} else {
			t, _, err := h.parseType(p.defToks, scope)
			if err != nil {
				return err
			}
			h.typeOf[p.def] = t
		}
	}
	return nil
}

// completeRest parses impl headers and field types.
func (h *harness) completeRest(di *defInfo) error {
	scope := h.scopeOf(di)
	switch di.kind {
	case base.DefImpl:
		self, rest, err := h.parseType(di.selfToks, scope)
		if err != nil {
			return fmt.Errorf("impl self type: %v", err)
		}
		if len(rest) > 0 {
			return fmt.Errorf("impl self type: trailing %q", rest[0].text)
		}
		h.typeOf[di.def] = self
		if di.trToks != nil {
			comps, rest := pathToks(di.trToks)
			trait, ok := h.defs[joinComps(comps)]
			if !ok {
				return fmt.Errorf("unknown trait %s", joinComps(comps))
			}
			args := []ty.GenericArg{ty.TypeArg(self)}
			if len(rest) > 0 && rest[0].text == "<" {
				more, r, err := h.parseArgList(rest, trait, 1, scope)
				if err != nil {
					return err
				}
				args = append(args, more...)
				rest = r
			}
			args = h.fillDefaults(trait, args)
			h.header[di.def] = &ty.ImplTraitHeader{TraitRef: ty.TraitRef{Def: trait, Args: ty.NewArgs(args...)}}
		}
	case base.DefStruct, base.DefEnum, base.DefUnion:
		for i := range di.variants {
			v := &di.variants[i]
			for _, f := range v.fields {
				t, _, err := h.parseType(f.toks, scope)
				if err != nil {
					return fmt.Errorf("field %s: %v", f.name, err)
				}
				v.tys = append(v.tys, t)
			}
		}
	}
	return nil
}

// fillDefaults appends the defaults of the trailing parameters of def that
// args does not cover.
func (h *harness) fillDefaults(def base.DefId, args []ty.GenericArg) []ty.GenericArg {
	g := h.info[def].generics
	for len(args) < g.Count() {
		p := g.ParamAt(h.tcx, len(args))
		d, ok := p.DefaultValue(h.tcx)
		if !ok {
			break
		}
		args = append(args, ty.Instantiate(d, ty.NewArgs(args...)))
	}
	return args
}

type scope map[string]ty.GenericArg

func (h *harness) scopeOf(di *defInfo) scope {
	s := scope{}
	g := di.generics
	for {
		for i := range g.OwnParams {
			p := &g.OwnParams[i]
			if strings.HasPrefix(p.Name, "synth") {
				continue
			}
			if _, ok := s[p.Name]; !ok {
				s[p.Name] = p.ToArg()
			}
		}
		if !g.Parent.IsValid() {
			break
		}
		g = h.info[g.Parent].generics
	}
	return s
}

// ---------------------------------------------------------------- providers

func (h *harness) provide() {
	tcx := h.tcx
	middle.GenericsOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, def base.DefId) *ty.Generics {
		di := h.info[def]
		if di == nil || di.generics == nil {
			return ty.NewGenerics(base.NoDef, 0, nil, false)
		}
		return di.generics
	})
	middle.TypeOfQuery.ProvideFor(tcx, func(_ *middle.Ctxt, def base.DefId) *ty.Ty {
		t, ok := h.typeOf[def]
		if !ok {
			base.Bugf("test: no type_of for %v", def)
		}
		return t
	})
	middle.ConstParamDefaultQuery.ProvideFor(tcx, func(_ *middle.Ctxt, def base.DefId) *ty.Const {
		return h.ctDefault[def]
	})
	middle.ImplTraitHeaderQuery.ProvideFor(tcx, func(_ *middle.Ctxt, def base.DefId) *ty.ImplTraitHeader {
		return h.header[def]
	})
	middle.CoroutineKindQuery.ProvideFor(tcx, func(_ *middle.Ctxt, def base.DefId) ty.CoroutineKind {
		return h.info[def].ck
	})
	middle.CodegenFnAttrsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, def base.DefId) *middle.CodegenFnAttrs {
		if di := h.info[def]; di != nil {
			a := di.attrs
			return &a
		}
		return middle.EmptyCodegenFnAttrs
	})
	// cross_crate_inlinable at opt-level 0 without incremental compilation:
	// closures, ctors and synthetic bodies, and fns with an inline hint.
	middle.CrossCrateInlinableQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, def base.DefId) bool {
		di := h.info[def]
		if di.attrs.ContainsExternIndicator() {
			return false
		}
		switch di.kind {
		case base.DefCtor, base.DefClosure, base.DefSyntheticCoroutineBody:
			return true
		case base.DefFn, base.DefAssocFn:
			switch di.attrs.Inline {
			case middle.InlineHint, middle.InlineAlways, middle.InlineForce:
				return true
			}
		}
		return false
	})
	middle.ParamEnvNormalizedForPostAnalysisQuery.ProvideFor(tcx, func(*middle.Ctxt, base.DefId) ty.ParamEnv {
		return ty.ParamEnv{}
	})
	// The test crate's one normalizable projection is `<Empty<T> as
	// Iterator>::Item` = T; rigid projections of identity-instantiated
	// impl headers normalize to themselves.
	middle.TryNormalizeGenericArgAfterErasingRegionsQuery.ProvideFor(tcx, func(_ *middle.Ctxt, in middle.ArgInput) middle.NormalizeResult {
		n := &itemNormalizer{item: h.defs["core::iter::traits::iterator::Iterator::Item"], empty: h.defs["core::iter::sources::empty::Empty"]}
		return middle.NormalizeResult{Arg: in.Arg.FoldWith(n), OK: true}
	})
}

type itemNormalizer struct{ item, empty base.DefId }

func (n *itemNormalizer) FoldTy(t *ty.Ty) *ty.Ty {
	if t.Flags()&ty.HasAlias == 0 {
		return t
	}
	t = ty.SuperFoldTy(n, t)
	if t.Kind() == ty.Alias && t.AliasKind() == ty.Projection && t.DefId() == n.item {
		if self := t.Args().TypeAt(0); self.Kind() == ty.Adt && self.AdtDef().Did == n.empty {
			return self.Args().TypeAt(0)
		}
	}
	return t
}

func (n *itemNormalizer) FoldConst(c *ty.Const) *ty.Const { return ty.SuperFoldConst(n, c) }

// ---------------------------------------------------------------- types and consts

var primTypes = map[string]*ty.Ty{
	"bool": ty.Types.Bool, "char": ty.Types.Char, "str": ty.Types.Str,
	"i8": ty.Types.I8, "i16": ty.Types.I16, "i32": ty.Types.I32, "i64": ty.Types.I64, "i128": ty.Types.I128, "isize": ty.Types.Isize,
	"u8": ty.Types.U8, "u16": ty.Types.U16, "u32": ty.Types.U32, "u64": ty.Types.U64, "u128": ty.Types.U128, "usize": ty.Types.Usize,
	"f16": ty.Types.F16, "f32": ty.Types.F32, "f64": ty.Types.F64, "f128": ty.Types.F128,
}

func expect(toks []token, s string) ([]token, error) {
	if len(toks) == 0 || toks[0].text != s {
		got := "end"
		if len(toks) > 0 {
			got = toks[0].text
		}
		return nil, fmt.Errorf("expected %q, got %q", s, got)
	}
	return toks[1:], nil
}

func (h *harness) parseType(toks []token, sc scope) (*ty.Ty, []token, error) {
	if len(toks) == 0 {
		return nil, nil, fmt.Errorf("expected a type")
	}
	t := toks[0]
	switch t.text {
	case "!":
		return ty.Types.Never, toks[1:], nil
	case "(":
		toks = toks[1:]
		var elems []*ty.Ty
		trailingComma := false
		for len(toks) > 0 && toks[0].text != ")" {
			e, r, err := h.parseType(toks, sc)
			if err != nil {
				return nil, nil, err
			}
			elems = append(elems, e)
			toks = r
			trailingComma = false
			if len(toks) > 0 && toks[0].text == "," {
				toks = toks[1:]
				trailingComma = true
			}
		}
		toks, err := expect(toks, ")")
		if err != nil {
			return nil, nil, err
		}
		if len(elems) == 1 && !trailingComma {
			return elems[0], toks, nil
		}
		return ty.NewTup(elems...), toks, nil
	case "[":
		elem, r, err := h.parseType(toks[1:], sc)
		if err != nil {
			return nil, nil, err
		}
		if len(r) > 0 && r[0].text == ";" {
			n, r2, err := h.parseConst(r[1:], ty.Types.Usize, sc)
			if err != nil {
				return nil, nil, err
			}
			r2, err = expect(r2, "]")
			return ty.NewArray(elem, n), r2, err
		}
		r, err = expect(r, "]")
		return ty.NewSlice(elem), r, err
	case "&":
		m := ty.Immut
		toks = toks[1:]
		if len(toks) > 0 && toks[0].text == "mut" {
			m, toks = ty.Mut, toks[1:]
		}
		e, r, err := h.parseType(toks, sc)
		if err != nil {
			return nil, nil, err
		}
		return ty.NewRef(e, m), r, nil
	case "*":
		m := ty.Immut
		if len(toks) < 2 {
			return nil, nil, fmt.Errorf("bad pointer")
		}
		if toks[1].text == "mut" {
			m = ty.Mut
		}
		e, r, err := h.parseType(toks[2:], sc)
		if err != nil {
			return nil, nil, err
		}
		return ty.NewPtr(e, m), r, nil
	case "unsafe", "extern", "fn":
		return h.parseFnPtr(toks, sc)
	case "dyn":
		return h.parseDyn(toks[1:], sc)
	case "pat":
		r, err := expect(toks[1:], "(")
		if err != nil {
			return nil, nil, err
		}
		base, r, err := h.parseType(r, sc)
		if err != nil {
			return nil, nil, err
		}
		r, err = expect(r, "is")
		if err != nil {
			return nil, nil, err
		}
		p, r, err := h.parsePat(r, base, sc)
		if err != nil {
			return nil, nil, err
		}
		r, err = expect(r, ")")
		return ty.NewPat(base, p), r, err
	}
	if t.kind == tIdent {
		if p, ok := primTypes[t.text]; ok {
			return p, toks[1:], nil
		}
		if a, ok := sc[t.text]; ok && a.IsType() {
			return a.Ty(), toks[1:], nil
		}
	}
	comps, rest := pathToks(toks)
	if len(comps) == 0 {
		return nil, nil, fmt.Errorf("unexpected %q in type", t.text)
	}
	key := joinComps(comps)
	def, ok := h.defs[key]
	if !ok {
		return nil, nil, fmt.Errorf("unknown path %s", key)
	}
	di := h.info[def]
	switch di.kind {
	case base.DefClosure, base.DefSyntheticCoroutineBody:
		args, r, err := h.parseClosureArgs(rest, di, sc)
		if err != nil {
			return nil, nil, err
		}
		switch {
		case di.synth == 4:
			return ty.NewCoroutineClosure(def, args), r, nil
		case di.ck.IsCoroutine() || di.kind == base.DefSyntheticCoroutineBody:
			return ty.NewCoroutine(def, args), r, nil
		}
		return ty.NewClosure(def, args), r, nil
	case base.DefForeignTy:
		return ty.NewForeign(def), rest, nil
	}
	var args []ty.GenericArg
	if len(rest) > 0 && rest[0].text == "<" {
		var err error
		args, rest, err = h.parseArgList(rest, def, 0, sc)
		if err != nil {
			return nil, nil, err
		}
	}
	switch di.kind {
	case base.DefStruct, base.DefEnum, base.DefUnion:
		args = h.fillDefaults(def, args)
		return ty.NewAdt(di.adt, ty.NewArgs(args...)), rest, nil
	case base.DefFn, base.DefAssocFn, base.DefCtor:
		return ty.NewFnDef(def, ty.NewArgs(args...)), rest, nil
	case base.DefAssocTy:
		return ty.NewProjection(def, ty.NewArgs(args...)), rest, nil
	}
	return nil, nil, fmt.Errorf("path %s is not a type", key)
}

// parseClosureArgs parses `<PARENT ARGS [| KIND]>` for a closure-like def
// and appends its synthetic arguments.
func (h *harness) parseClosureArgs(toks []token, di *defInfo, sc scope) (ty.GenericArgs, []token, error) {
	var args []ty.GenericArg
	kind := ty.Types.Unit
	if len(toks) > 0 && toks[0].text == "<" {
		toks = toks[1:]
		i := 0
		for len(toks) > 0 && toks[0].text != ">" && toks[0].text != "|" {
			p := di.generics.ParamAt(h.tcx, i)
			a, r, err := h.parseArg(toks, p, sc)
			if err != nil {
				return ty.GenericArgs{}, nil, err
			}
			args = append(args, a)
			toks = r
			i++
			if len(toks) > 0 && toks[0].text == "," {
				toks = toks[1:]
			}
		}
		if len(toks) > 0 && toks[0].text == "|" {
			k, r, err := h.parseType(toks[1:], sc)
			if err != nil {
				return ty.GenericArgs{}, nil, err
			}
			kind, toks = k, r
		}
		var err error
		toks, err = expect(toks, ">")
		if err != nil {
			return ty.GenericArgs{}, nil, err
		}
	}
	if len(args) != di.generics.ParentCount {
		return ty.GenericArgs{}, nil, fmt.Errorf("closure %v needs %d parent args, got %d", di.def, di.generics.ParentCount, len(args))
	}
	for i := range di.synth {
		if i == 0 {
			args = append(args, ty.TypeArg(kind))
		} else {
			args = append(args, ty.TypeArg(ty.Types.Unit))
		}
	}
	return ty.NewArgs(args...), toks, nil
}

// parseArgList parses `<A, B, ..>` for def's parameters starting at index
// first.
func (h *harness) parseArgList(toks []token, def base.DefId, first int, sc scope) ([]ty.GenericArg, []token, error) {
	g := h.info[def].generics
	toks = toks[1:]
	var args []ty.GenericArg
	for i := first; len(toks) > 0 && toks[0].text != ">"; i++ {
		if i >= g.Count() {
			return nil, nil, fmt.Errorf("too many args for %v", def)
		}
		a, r, err := h.parseArg(toks, g.ParamAt(h.tcx, i), sc)
		if err != nil {
			return nil, nil, err
		}
		args = append(args, a)
		toks = r
		if len(toks) > 0 && toks[0].text == "," {
			toks = toks[1:]
		}
	}
	toks, err := expect(toks, ">")
	return args, toks, err
}

func (h *harness) paramConstTy(p *ty.GenericParamDef) *ty.Ty {
	for _, di := range h.info {
		for i := range di.params {
			if di.params[i].def == p.Def {
				return di.params[i].cty
			}
		}
	}
	panic("unknown const param")
}

func (h *harness) parseArg(toks []token, p *ty.GenericParamDef, sc scope) (ty.GenericArg, []token, error) {
	if p.Kind == ty.ConstParamKind {
		c, r, err := h.parseConst(toks, h.paramConstTy(p), sc)
		if err != nil {
			return ty.GenericArg{}, nil, err
		}
		return ty.ConstArg(c), r, nil
	}
	t, r, err := h.parseType(toks, sc)
	if err != nil {
		return ty.GenericArg{}, nil, err
	}
	return ty.TypeArg(t), r, nil
}

func (h *harness) parseFnPtr(toks []token, sc scope) (*ty.Ty, []token, error) {
	safety := ty.Safe
	abi := ty.AbiRust
	if toks[0].text == "unsafe" {
		safety = ty.Unsafe
		toks = toks[1:]
	}
	if toks[0].text == "extern" {
		name := toks[1].text
		a, ok := ty.ParseAbi(name)
		if !ok {
			return nil, nil, fmt.Errorf("unknown ABI %q", name)
		}
		abi = a
		toks = toks[2:]
	}
	toks, err := expect(toks, "fn")
	if err != nil {
		return nil, nil, err
	}
	toks, err = expect(toks, "(")
	if err != nil {
		return nil, nil, err
	}
	var ins []*ty.Ty
	variadic := false
	for len(toks) > 0 && toks[0].text != ")" {
		if toks[0].text == "..." {
			variadic = true
			toks = toks[1:]
			continue
		}
		in, r, err := h.parseType(toks, sc)
		if err != nil {
			return nil, nil, err
		}
		ins = append(ins, in)
		toks = r
		if len(toks) > 0 && toks[0].text == "," {
			toks = toks[1:]
		}
	}
	toks, err = expect(toks, ")")
	if err != nil {
		return nil, nil, err
	}
	out := ty.Types.Unit
	if len(toks) > 0 && toks[0].text == "->" {
		out, toks, err = h.parseType(toks[1:], sc)
		if err != nil {
			return nil, nil, err
		}
	}
	return ty.NewFnPtr(ty.NewFnSig(ins, out, variadic, safety, abi)), toks, nil
}

// findAssoc finds the associated type name of trait or its supertraits.
func (h *harness) findAssoc(trait base.DefId, name string) (base.DefId, bool) {
	if d, ok := h.defs[h.pathOf(trait)+"::"+name]; ok {
		return d, true
	}
	for _, s := range h.info[trait].supers {
		if d, ok := h.findAssoc(h.defs[s], name); ok {
			return d, true
		}
	}
	return base.NoDef, false
}

func (h *harness) parseDyn(toks []token, sc scope) (*ty.Ty, []token, error) {
	var eps []ty.ExistentialPredicate
	for {
		comps, rest := pathToks(toks)
		key := joinComps(comps)
		trait, ok := h.defs[key]
		if !ok {
			return nil, nil, fmt.Errorf("unknown trait %s", key)
		}
		di := h.info[trait]
		var args []ty.GenericArg
		var projs []ty.ExistentialPredicate
		if len(rest) > 0 && rest[0].text == "<" {
			rest = rest[1:]
			i := 1
			for len(rest) > 0 && rest[0].text != ">" {
				if len(rest) > 1 && rest[1].text == "=" {
					assoc, ok := h.findAssoc(trait, rest[0].text)
					if !ok {
						return nil, nil, fmt.Errorf("no associated item %s in %s", rest[0].text, key)
					}
					t, r, err := h.parseType(rest[2:], sc)
					if err != nil {
						return nil, nil, err
					}
					projs = append(projs, ty.ExistentialPredicate{Kind: ty.ExProjection, Def: assoc, Term: ty.TypeTerm(t)})
					rest = r
				} else {
					a, r, err := h.parseArg(rest, di.generics.ParamAt(h.tcx, i), sc)
					if err != nil {
						return nil, nil, err
					}
					args = append(args, a)
					rest = r
					i++
				}
				if len(rest) > 0 && rest[0].text == "," {
					rest = rest[1:]
				}
			}
			rest = rest[1:]
		}
		if di.auto {
			eps = append(eps, ty.ExAutoTraitPred(trait))
		} else {
			full := h.fillDefaults(trait, append([]ty.GenericArg{ty.TypeArg(ty.Types.TraitObjectDummySelf)}, args...))
			exArgs := ty.NewArgs(full...).Suffix(1)
			eps = append(eps, ty.ExTraitPred(ty.ExistentialTraitRef{Def: trait, Args: exArgs}))
			for i := range projs {
				projs[i].Args = exArgs
			}
			eps = append(eps, projs...)
		}
		toks = rest
		if len(toks) > 0 && toks[0].text == "+" {
			toks = toks[1:]
			continue
		}
		break
	}
	return ty.NewDynamic(ty.NewExistentialPredicates(eps...)), toks, nil
}

func (h *harness) parsePat(toks []token, base *ty.Ty, sc scope) (*ty.Pattern, []token, error) {
	var alts []*ty.Pattern
	for {
		var p *ty.Pattern
		if len(toks) > 1 && toks[0].text == "!" && toks[1].text == "null" {
			p, toks = ty.NotNullPattern, toks[2:]
		} else {
			lo, r, err := h.parseConst(toks, base, sc)
			if err != nil {
				return nil, nil, err
			}
			r, err = expect(r, "..=")
			if err != nil {
				return nil, nil, err
			}
			hi, r, err := h.parseConst(r, base, sc)
			if err != nil {
				return nil, nil, err
			}
			p, toks = ty.NewRangePattern(lo, hi), r
		}
		alts = append(alts, p)
		if len(toks) > 0 && toks[0].text == "|" {
			toks = toks[1:]
			continue
		}
		break
	}
	if len(alts) == 1 {
		return alts[0], toks, nil
	}
	return ty.NewOrPattern(alts...), toks, nil
}

func parseRustChar(s string) (rune, error) {
	if !strings.HasPrefix(s, "\\") {
		r, _ := utf8.DecodeRuneInString(s)
		return r, nil
	}
	switch {
	case s == "\\0":
		return 0, nil
	case s == "\\n":
		return '\n', nil
	case strings.HasPrefix(s, "\\u{"):
		v, err := strconv.ParseUint(strings.TrimSuffix(s[3:], "}"), 16, 32)
		return rune(v), err
	}
	return 0, fmt.Errorf("unsupported escape %q", s)
}

func u8Consts(s string) []*ty.Const {
	cs := make([]*ty.Const, len(s))
	for i := range len(s) {
		cs[i] = ty.NewIntConst(ty.Types.U8, base.U128From64(uint64(s[i])))
	}
	return cs
}

// parseConst parses a constant of type t.
func (h *harness) parseConst(toks []token, t *ty.Ty, sc scope) (*ty.Const, []token, error) {
	if len(toks) == 0 {
		return nil, nil, fmt.Errorf("expected a const")
	}
	if toks[0].kind == tIdent {
		if a, ok := sc[toks[0].text]; ok && a.IsConst() {
			return a.Const(), toks[1:], nil
		}
	}
	switch t.Kind() {
	case ty.Int, ty.Uint:
		neg := false
		if toks[0].text == "-" {
			neg, toks = true, toks[1:]
		}
		if toks[0].kind != tNum {
			return nil, nil, fmt.Errorf("expected a number, got %q", toks[0].text)
		}
		v, ok := new(big.Int).SetString(toks[0].text, 0)
		if !ok {
			return nil, nil, fmt.Errorf("bad number %q", toks[0].text)
		}
		if neg {
			v.Neg(v)
		}
		if v.Sign() < 0 {
			v.Add(v, new(big.Int).Lsh(big.NewInt(1), 128))
		}
		return ty.NewIntConst(t, base.U128FromBig(v)), toks[1:], nil
	case ty.Bool:
		return ty.NewBoolConst(toks[0].text == "true"), toks[1:], nil
	case ty.Char:
		r, err := parseRustChar(toks[0].text)
		if err != nil {
			return nil, nil, err
		}
		return ty.NewValueConst(t, ty.LeafValTree(ty.ScalarIntFromChar(r))), toks[1:], nil
	case ty.Str:
		return ty.NewValueConst(t, ty.BranchValTree(u8Consts(unescape(toks[0].text))...)), toks[1:], nil
	case ty.Ref:
		if toks[0].kind == tStr {
			c, r, err := h.parseConst(toks, t.Elem(), sc)
			if err != nil {
				return nil, nil, err
			}
			return ty.NewValueConst(t, c.ValTree()), r, nil
		}
		r, err := expect(toks, "&")
		if err != nil {
			return nil, nil, err
		}
		c, r, err := h.parseConst(r, t.Elem(), sc)
		if err != nil {
			return nil, nil, err
		}
		return ty.NewValueConst(t, c.ValTree()), r, nil
	case ty.Array, ty.Slice, ty.Tuple:
		open, close := "[", "]"
		if t.Kind() == ty.Tuple {
			open, close = "(", ")"
		}
		r, err := expect(toks, open)
		if err != nil {
			return nil, nil, err
		}
		var elems []*ty.Const
		for i := 0; len(r) > 0 && r[0].text != close; i++ {
			et := t
			if t.Kind() == ty.Tuple {
				et = t.TupleFields().At(i)
			} else {
				et = t.Elem()
			}
			c, r2, err := h.parseConst(r, et, sc)
			if err != nil {
				return nil, nil, err
			}
			elems = append(elems, c)
			r = r2
			if len(r) > 0 && r[0].text == "," {
				r = r[1:]
			}
		}
		r, err = expect(r, close)
		return ty.NewValueConst(t, ty.BranchValTree(elems...)), r, err
	case ty.Adt:
		comps, r := pathToks(toks)
		def, ok := h.defs[joinComps(comps)]
		if !ok {
			return nil, nil, fmt.Errorf("unknown value path %s", joinComps(comps))
		}
		adi := h.info[t.AdtDef().Did]
		vi := -1
		for i := range adi.variants {
			if adi.variants[i].def == def {
				vi = i
			}
		}
		if vi < 0 {
			return nil, nil, fmt.Errorf("%s is not a variant of %v", joinComps(comps), t)
		}
		v := &adi.variants[vi]
		var children []*ty.Const
		if t.AdtDef().IsEnum() {
			children = append(children, ty.NewIntConst(ty.Types.U32, base.U128From64(uint64(vi))))
		}
		fieldTy := func(i int) *ty.Ty { return ty.Instantiate(v.tys[i], t.Args()) }
		switch {
		case len(r) > 0 && r[0].text == "(":
			r = r[1:]
			for i := 0; r[0].text != ")"; i++ {
				c, r2, err := h.parseConst(r, fieldTy(i), sc)
				if err != nil {
					return nil, nil, err
				}
				children = append(children, c)
				r = r2
				if r[0].text == "," {
					r = r[1:]
				}
			}
			r = r[1:]
		case len(r) > 0 && r[0].text == "{":
			r = r[1:]
			vals := make([]*ty.Const, len(v.fields))
			for r[0].text != "}" {
				name := r[0].text
				fi := -1
				for i := range v.fields {
					if v.fields[i].name == name {
						fi = i
					}
				}
				if fi < 0 {
					return nil, nil, fmt.Errorf("no field %s", name)
				}
				c, r2, err := h.parseConst(r[2:], fieldTy(fi), sc)
				if err != nil {
					return nil, nil, err
				}
				vals[fi] = c
				r = r2
				if r[0].text == "," {
					r = r[1:]
				}
			}
			r = r[1:]
			children = append(children, vals...)
		}
		return ty.NewValueConst(t, ty.BranchValTree(children...)), r, nil
	}
	return nil, nil, fmt.Errorf("unsupported const type %v", t)
}

func unescape(s string) string {
	if !strings.Contains(s, "\\") {
		return s
	}
	u, err := strconv.Unquote(`"` + s + `"`)
	if err != nil {
		panic(err)
	}
	return u
}

// ---------------------------------------------------------------- instances

var instTags = map[string]ty.InstanceKindTag{
	"vtable": ty.InstVTableShim, "reify": ty.InstReifyShim, "reify_fnptr": ty.InstReifyShim,
	"reify_vtable": ty.InstReifyShim, "fnptr": ty.InstFnPtrShim, "once": ty.InstClosureOnceShim,
	"clone": ty.InstCloneShim, "drop": ty.InstDropGlue, "virtual": ty.InstVirtual,
	"tls": ty.InstThreadLocalShim, "by_move": ty.InstConstructCoroutineInClosureShim,
	"by_ref": ty.InstConstructCoroutineInClosureShim, "futuredrop": ty.InstFutureDropPollShim,
	"intrinsic": ty.InstIntrinsic,
}

func (h *harness) parseInst(toks []token) (instCase, error) {
	toks = toks[1:]
	k := ty.InstanceKind{Tag: ty.InstItem}
	tag := ""
	if tg, ok := instTags[toks[0].text]; ok && len(toks) > 1 && toks[1].text != "::" {
		tag = toks[0].text
		k.Tag = tg
		toks = toks[1:]
	}
	switch tag {
	case "reify_fnptr":
		k.Reify = ty.ReifyFnPtr
	case "reify_vtable":
		k.Reify = ty.ReifyVtable
	case "by_move":
		k.Flag = true
	}
	comps, rest := pathToks(toks)
	key := joinComps(comps)
	def, ok := h.defs[key]
	if !ok {
		return instCase{}, fmt.Errorf("unknown path %s", key)
	}
	k.Def = def
	di := h.info[def]
	var args ty.GenericArgs
	switch {
	case di.kind == base.DefClosure || di.kind == base.DefSyntheticCoroutineBody:
		a, r, err := h.parseClosureArgs(rest, di, scope{})
		if err != nil {
			return instCase{}, err
		}
		args, rest = a, r
	case len(rest) > 0 && rest[0].text == "<":
		a, r, err := h.parseArgList(rest, def, 0, scope{})
		if err != nil {
			return instCase{}, err
		}
		args, rest = ty.NewArgs(a...), r
	}
	if len(rest) > 0 {
		return instCase{}, fmt.Errorf("trailing %q", rest[0].text)
	}
	switch k.Tag {
	case ty.InstDropGlue, ty.InstFnPtrShim, ty.InstCloneShim:
		k.Ty = args.TypeAt(0)
	case ty.InstClosureOnceShim:
		if c := args.TypeAt(0); c.Kind() == ty.Closure {
			k.Def2 = c.DefId()
		}
	}
	return instCase{inst: ty.Instance{Def: k, Args: args}}, nil
}
