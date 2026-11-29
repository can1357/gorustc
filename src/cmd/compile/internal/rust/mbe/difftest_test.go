package mbe

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// The differential tests expand every case in testdata/cases with a small
// expansion driver and compare the `expanding ...` / `to ...` notes with
// the golden traces rustc printed under `trace_macros!(true)` (see
// testdata/gen.sh). The driver finds macro definitions and invocations at
// the token level, in rustc's depth-first expansion order; cases are
// written so that this is exact (no std macros, no macros inside builtin
// macro arguments, unique macro names per file).

func TestDifferential(t *testing.T) {
	files, err := filepath.Glob("testdata/cases/*.rs")
	if err != nil || len(files) == 0 {
		t.Fatalf("no test cases: %v", err)
	}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".rs")
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			runDiffCase(t, f, "testdata/golden/"+name+".txt")
		})
	}
}

func caseEdition(src string) base.Edition {
	if rest, ok := strings.CutPrefix(src, "// edition:"); ok {
		if ed, ok := base.ParseEdition(rest[:4]); ok {
			return ed
		}
	}
	return base.Edition2021
}

// miniDriver is the test expansion driver.
type miniDriver struct {
	t      *testing.T
	env    *Env
	file   *base.SourceFile
	ed     base.Edition
	macros map[string]*Macro
	groups map[string][]string
	order  []string
	// expansions counts expansions, to stop runaway recursion.
	expansions int
}

func newMiniDriver(t *testing.T, path string, src []byte) (*miniDriver, syntax.TokenStream) {
	ed := caseEdition(string(src))
	sm := base.NewSourceMap()
	f := sm.AddFile(path, src, 0, ed)
	ts, err := syntax.LexFile(f)
	if err != nil {
		t.Fatalf("lex: %v", err)
	}
	sess := syntax.NewParseSess(sm)
	sess.DefaultEdition = ed
	d := &miniDriver{
		t:      t,
		env:    &Env{Sess: sess, Crate: 0, MetavarSpans: NewMetavarSpans()},
		file:   f,
		ed:     ed,
		macros: make(map[string]*Macro),
		groups: make(map[string][]string),
	}
	return d, ts
}

func runDiffCase(t *testing.T, path, golden string) {
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	d, ts := newMiniDriver(t, path, src)
	d.walk(ts, base.RootExpn, "")

	want, wantOrder := readGolden(t, golden)
	for _, k := range wantOrder {
		w, g := want[k], d.groups[k]
		for i := 0; i < len(w) || i < len(g); i++ {
			var wn, gn string
			if i < len(w) {
				wn = w[i]
			}
			if i < len(g) {
				gn = g[i]
			}
			if wn != gn {
				t.Errorf("%s:%s: note %d differs\nwant: %s\ngot:  %s", filepath.Base(path), k, i, wn, gn)
				break
			}
		}
	}
	for _, k := range d.order {
		if _, ok := want[k]; !ok {
			t.Errorf("%s:%s: unexpected expansion group, first note: %s", filepath.Base(path), k, d.groups[k][0])
		}
	}
}

func readGolden(t *testing.T, path string) (map[string][]string, []string) {
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	groups := make(map[string][]string)
	var order []string
	var key string
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "== "):
			key = line[3:]
			if _, ok := groups[key]; !ok {
				order = append(order, key)
			}
		case strings.HasPrefix(line, "> "):
			groups[key] = append(groups[key], line[2:])
		case strings.HasPrefix(line, "| "):
			n := len(groups[key]) - 1
			groups[key][n] += "\n" + line[2:]
		case line == "":
		default:
			t.Fatalf("%s: bad golden line %q", path, line)
		}
	}
	return groups, order
}

func (d *miniDriver) note(group, s string) {
	if _, ok := d.groups[group]; !ok {
		d.order = append(d.order, group)
	}
	d.groups[group] = append(d.groups[group], s)
}

func (d *miniDriver) tts(ts syntax.TokenStream) string {
	return syntax.TTsToString(ts, d.env.spanEdition)
}

func isTok(tt *syntax.TokenTree, k syntax.TokenKind) bool {
	return tt.Group == nil && tt.Token.Kind == k
}

// define compiles a macro definition found in the token stream.
func (d *miniDriver) define(name base.Ident, body *syntax.DelimArgs, macroRules bool, span base.Span) {
	def, err := DefFromAST(&syntax.MacroDef{Body: body, MacroRules: macroRules}, name.Name, span, d.ed, nil)
	if err != nil {
		d.t.Errorf("macro %s: %v", name.Name, err)
		return
	}
	m, err := Compile(def)
	if err != nil {
		d.t.Errorf("compiling macro %s: %v", name.Name, err)
		return
	}
	d.macros[name.Name] = m
}

// walk expands the invocations in ts in rustc's order. parent is the
// expansion that produced ts; group is the location of the outermost
// invocation ("" at top level).
func (d *miniDriver) walk(ts syntax.TokenStream, parent base.ExpnId, group string) {
	trees := ts.Trees()
	for i := 0; i < len(trees); i++ {
		tt := &trees[i]
		if tt.Group != nil {
			d.walk(tt.Group.Stream, parent, group)
			continue
		}
		tok := tt.Token
		// `#[cfg(pred)] path!(..)` with a false predicate: rustc strips the
		// invocation before expanding it.
		if tok.Kind == syntax.TokPound && i+1 < len(trees) {
			if pred, ok := cfgAttr(&trees[i+1]); ok && !evalCfg(pred) {
				if n := invocationLen(trees[i+2:]); n > 0 {
					i += 1 + n
				}
			}
			continue
		}
		if tok.Kind != syntax.TokIdent {
			continue
		}
		// macro_rules! name { ... }
		if tok.IsKeyword(syntax.KwMacroRules) && i+3 < len(trees) && isTok(&trees[i+1], syntax.TokBang) &&
			trees[i+2].Token.Kind == syntax.TokIdent && trees[i+2].Group == nil && trees[i+3].Group != nil {
			g := trees[i+3].Group
			id, _, _ := trees[i+2].Token.Ident()
			d.define(id, &syntax.DelimArgs{DSpan: g.DSpan, Delim: g.Delim, Tokens: g.Stream}, true, tok.Span.To(g.DSpan.Entire()))
			i += 3
			continue
		}
		// macro name { ... } / macro name(...) { ... }
		if tok.IsKeyword(syntax.KwMacro) && i+2 < len(trees) && trees[i+1].Group == nil &&
			trees[i+1].Token.Kind == syntax.TokIdent && trees[i+2].Group != nil {
			id, _, _ := trees[i+1].Token.Ident()
			g := trees[i+2].Group
			if g.Delim.Kind == syntax.DelimBrace {
				d.define(id, &syntax.DelimArgs{DSpan: g.DSpan, Delim: g.Delim, Tokens: g.Stream}, false, tok.Span.To(g.DSpan.Entire()))
				i += 2
				continue
			}
			if i+3 < len(trees) && trees[i+3].Group != nil && trees[i+3].Group.Delim.Kind == syntax.DelimBrace {
				params, bodyTT := trees[i+2], trees[i+3]
				ps, bs := params.Span(), bodyTT.Span()
				arrow := syntax.TokenAlone(syntax.NewToken(syntax.TokFatArrow, base.Span{Lo: ps.Hi, Hi: bs.Lo, Ctxt: ps.Ctxt}))
				body := &syntax.DelimArgs{
					DSpan:  syntax.DelimSpan{Open: base.Span{Lo: ps.Lo, Hi: ps.Lo, Ctxt: ps.Ctxt}, Close: base.Span{Lo: bs.Hi, Hi: bs.Hi, Ctxt: bs.Ctxt}},
					Delim:  syntax.Brace,
					Tokens: syntax.NewTokenStream([]syntax.TokenTree{params, arrow, bodyTT}),
				}
				d.define(id, body, false, tok.Span.To(bs))
				i += 3
				continue
			}
		}
		if i+2 >= len(trees) || !isTok(&trees[i+1], syntax.TokBang) || trees[i+2].Group == nil {
			continue
		}
		g := trees[i+2].Group
		i += 2
		m := d.macros[tok.Name()]
		if m == nil {
			continue // not a declarative macro of this file: its arguments are not code
		}
		start := tok.Span
		for j := i - 2; j >= 2 && isTok(&trees[j-1], syntax.TokPathSep) && trees[j-2].Group == nil &&
			trees[j-2].Token.Kind == syntax.TokIdent; j -= 2 {
			start = trees[j-2].Token.Span
		}
		callSite := start.To(g.DSpan.Entire())
		key := group
		if key == "" {
			l, c := d.file.LineCol(callSite.Lo)
			key = fmt.Sprintf("%d:%d", l, c)
		}
		d.expansions++
		if d.expansions > 10000 {
			d.t.Fatalf("too many expansions")
		}
		expn := base.NewExpn(base.ExpnData{
			Kind:         base.MacroExpnKind(base.MacroBang, m.Name()),
			Parent:       parent,
			CallSite:     callSite,
			DefSite:      m.DefSpan(),
			Edition:      m.Edition(),
			MacroDefId:   base.NoDef,
			ParentModule: base.NoDef,
		})
		name := m.Name()
		if syntax.IsRawGuess(name, d.ed) {
			name = "r#" + name // rustc prints the macro's Ident
		}
		d.note(key, fmt.Sprintf("expanding `%s! { %s }`", name, d.tts(g.Stream)))
		out, _, err := m.Expand(d.env, expn, callSite, g.Stream)
		if err != nil {
			d.note(key, "ERROR: "+err.Error())
			continue
		}
		d.note(key, fmt.Sprintf("to `%s`", d.tts(out)))
		d.walk(out, expn, key)
	}
}

// cfgAttr returns the predicate of a `[cfg(pred)]` attribute group.
func cfgAttr(tt *syntax.TokenTree) (syntax.TokenStream, bool) {
	g := tt.Group
	if g == nil || g.Delim.Kind != syntax.DelimBracket || g.Stream.Len() != 2 {
		return syntax.TokenStream{}, false
	}
	name, args := g.Stream.Get(0), g.Stream.Get(1)
	if name.Group != nil || !name.Token.IsIdentNamed("cfg") || args.Group == nil || args.Group.Delim.Kind != syntax.DelimParen {
		return syntax.TokenStream{}, false
	}
	return args.Group.Stream, true
}

// evalCfg evaluates a cfg predicate for the test target: only `unix` is
// set.
func evalCfg(ts syntax.TokenStream) bool {
	trees := ts.Trees()
	if len(trees) == 0 || trees[0].Group != nil {
		return false
	}
	name := trees[0].Token.Name()
	if len(trees) == 1 {
		return name == "unix"
	}
	if trees[1].Group == nil {
		return false // name = "value"
	}
	var args []bool
	var cur []syntax.TokenTree
	for _, a := range trees[1].Group.Stream.Trees() {
		if a.Group == nil && a.Token.Kind == syntax.TokComma {
			args = append(args, evalCfg(syntax.NewTokenStream(cur)))
			cur = nil
			continue
		}
		cur = append(cur, a)
	}
	if len(cur) > 0 {
		args = append(args, evalCfg(syntax.NewTokenStream(cur)))
	}
	switch name {
	case "all":
		for _, b := range args {
			if !b {
				return false
			}
		}
		return true
	case "any":
		for _, b := range args {
			if b {
				return true
			}
		}
		return false
	case "not":
		return len(args) == 1 && !args[0]
	}
	return false
}

// invocationLen returns the number of token trees of a macro invocation
// `a::b!(..)` at the start of trees, or 0.
func invocationLen(trees []syntax.TokenTree) int {
	i := 0
	for i+1 < len(trees) && isTok(&trees[i+1], syntax.TokPathSep) {
		i += 2
	}
	if i+2 < len(trees) && trees[i].Group == nil && trees[i].Token.Kind == syntax.TokIdent &&
		isTok(&trees[i+1], syntax.TokBang) && trees[i+2].Group != nil {
		return i + 3
	}
	return 0
}
