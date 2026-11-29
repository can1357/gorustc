package mbe

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/syntax"
)

// TestMetadataRoundtrip checks that a declarative macro behaves the same
// whether it is compiled from the defining crate's AST in the same session
// or from its definition data decoded in another session, as a downstream
// compile sees it through metadata.
//
// Session A parses every file of core, alloc and std, compiles every
// `macro_rules!` and `macro` definition with [DefFromAST] and expands every
// invocation of them found in the same sources. Session B has its own
// source map, with the same files registered in a different order at
// different positions, and no AST: each [Def] and each invocation's
// arguments go through a byte encoding with file-relative spans and
// syntax contexts as mark chains (what metadata stores) and are decoded
// into B. Every expansion is repeated in B with the corresponding
// expansion id, and the results (token kinds, spacing, delimiters, spans
// mapped back to file-relative positions, and the mark chains of all
// contexts, of interpolated identifiers' own spans too) or the errors must
// be identical. Macro definitions produced by these expansions, whose
// tokens carry expansion marks, are compiled and invoked the same way.
func TestMetadataRoundtrip(t *testing.T) {
	lib := filepath.Join(os.Getenv("HOME"), ".rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu/lib/rustlib/src/rust/library")
	if _, err := os.Stat(lib); err != nil {
		t.Skipf("standard library sources not found: %v", err)
	}
	if testing.Short() || raceEnabled {
		t.Skip("parses core, alloc and std (single-threaded; too slow under -race)")
	}
	rt := newRoundtrip(t)
	for i, name := range []string{"core", "alloc", "std"} {
		rt.loadCrate(base.CrateNum(i+1), filepath.Join(lib, name, "src"))
	}
	rt.run()
	t.Logf("%d macro definitions, %d invocations expanded both ways (%d failed identically), %d generated definitions, %d generated invocations",
		rt.nDefs, rt.nInvocs, rt.nFailed, rt.nGenDefs, rt.nGenInvocs)
	if rt.nDefs < 300 || rt.nInvocs < 1000 || rt.nGenInvocs < 20 {
		t.Errorf("corpus too small")
	}
}

// rtFile is a source file registered in both sessions.
type rtFile struct {
	path       string
	src        []byte
	krate      base.CrateNum
	fileA      *base.SourceFile
	fileB      *base.SourceFile
	defs       []rtDef
	invocs     []*syntax.MacCall
	parseError error
}

type rtDef struct {
	def   *Def
	krate base.CrateNum
}

type roundtrip struct {
	t          *testing.T
	envA, envB *Env
	files      []*rtFile
	// defs maps crate and macro name to the definitions (cfg variants).
	defs map[base.CrateNum]map[string][]rtDef
	// expnIdx numbers paired expansions: the i'th expansion of session A
	// corresponds to the i'th of session B.
	expnA, expnB []base.ExpnId
	idxOf        map[base.ExpnId]int

	nDefs, nInvocs, nFailed, nGenDefs, nGenInvocs int
}

func newRoundtrip(t *testing.T) *roundtrip {
	mk := func() *Env {
		sess := syntax.NewParseSess(base.NewSourceMap())
		sess.DefaultEdition = base.Edition2024
		return &Env{Sess: sess, MetavarSpans: NewMetavarSpans()}
	}
	return &roundtrip{t: t, envA: mk(), envB: mk(), defs: make(map[base.CrateNum]map[string][]rtDef), idxOf: make(map[base.ExpnId]int)}
}

// macroCollector gathers macro definitions (with their item attributes)
// and macro invocations of a parsed file.
type macroCollector struct {
	syntax.DefaultVisitor
	f       *rtFile
	defErrs []error
}

func (c *macroCollector) VisitItem(v syntax.Visitor, it *syntax.Item) {
	if md, ok := it.Kind.(*syntax.ItemMacroDef); ok {
		d, err := DefFromAST(&md.Def, md.Ident.Name, it.Span, base.Edition2024, it.Attrs)
		if err != nil {
			c.defErrs = append(c.defErrs, err)
		} else if !isBuiltinMacro(it.Attrs) {
			c.f.defs = append(c.f.defs, rtDef{def: d, krate: c.f.krate})
		}
	}
	syntax.WalkItem(v, it)
}

func isBuiltinMacro(attrs []*syntax.Attribute) bool {
	for _, a := range attrs {
		if a.HasName("rustc_builtin_macro") {
			return true
		}
	}
	return false
}

func (c *macroCollector) VisitMacCall(v syntax.Visitor, m *syntax.MacCall) {
	c.f.invocs = append(c.f.invocs, m)
	c.DefaultVisitor.VisitMacCall(v, m)
}

func (rt *roundtrip) loadCrate(krate base.CrateNum, dir string) {
	var paths []string
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".rs") {
			paths = append(paths, p)
		}
		return nil
	})
	slices.Sort(paths)
	for _, p := range paths {
		src, err := os.ReadFile(p)
		if err != nil {
			rt.t.Fatal(err)
		}
		f := &rtFile{path: p, src: src, krate: krate}
		f.fileA = rt.envA.Sess.SourceMap.AddFile(p, src, krate, base.Edition2024)
		c := &macroCollector{f: f}
		crate, err := syntax.ParseFile(rt.envA.Sess, f.fileA)
		if err != nil {
			f.parseError = err
			rt.t.Logf("skipping %s: %v", p, err)
		} else {
			syntax.WalkCrate(c, crate)
		}
		for _, err := range c.defErrs {
			rt.t.Errorf("%s: %v", p, err)
		}
		rt.files = append(rt.files, f)
	}
}

// registerB registers the files in session B in reverse order after a
// padding file, so that every position differs from session A.
func (rt *roundtrip) registerB() {
	rt.envB.Sess.SourceMap.AddFile("<padding>", make([]byte, 4321), 0, base.Edition2015)
	for i := len(rt.files) - 1; i >= 0; i-- {
		f := rt.files[i]
		f.fileB = rt.envB.Sess.SourceMap.AddFile(f.path, f.src, f.krate, base.Edition2024)
	}
}

func (rt *roundtrip) run() {
	rt.registerB()
	for _, f := range rt.files {
		for _, d := range f.defs {
			m := rt.defs[d.krate]
			if m == nil {
				m = make(map[string][]rtDef)
				rt.defs[d.krate] = m
			}
			m[d.def.Name] = append(m[d.def.Name], d)
			rt.nDefs++
		}
	}
	// Invocations per macro are capped so that the test stays fast; the
	// first invocations in file order are taken.
	const perMacro = 40
	count := make(map[*Def]int)
	for _, f := range rt.files {
		for _, inv := range f.invocs {
			segs := inv.Path.Segments
			name := segs[len(segs)-1].Ident.Name
			for _, d := range rt.candidates(f.krate, name) {
				if count[d.def] >= perMacro {
					continue
				}
				count[d.def]++
				rt.compareInvocation(f.krate, d.def, inv.Path.Span.To(inv.Args.DSpan.Entire()), inv.Args.Tokens, 0)
			}
		}
	}
}

// candidates returns the definitions an invocation `name!` in krate may
// refer to: those of its own crate, else of alloc, else of core.
func (rt *roundtrip) candidates(krate base.CrateNum, name string) []rtDef {
	for k := krate; k >= 1; k-- {
		if ds := rt.defs[k][name]; len(ds) > 0 {
			return ds
		}
	}
	return nil
}

// pairExpn creates the expansion of one invocation in both sessions.
func (rt *roundtrip) pairExpn(name string, ed base.Edition, callA base.Span, parentA base.ExpnId) (base.ExpnId, base.ExpnId) {
	callB := rt.mapSpan(callA)
	parentB := base.RootExpn
	if parentA != base.RootExpn {
		parentB = rt.expnB[rt.idxOf[parentA]]
	}
	mk := func(call base.Span, parent base.ExpnId) base.ExpnId {
		return base.NewExpn(base.ExpnData{Kind: base.MacroExpnKind(base.MacroBang, name), Parent: parent, CallSite: call,
			Edition: ed, MacroDefId: base.NoDef, ParentModule: base.NoDef})
	}
	a, b := mk(callA, parentA), mk(callB, parentB)
	rt.idxOf[a] = len(rt.expnA)
	rt.idxOf[b] = len(rt.expnB)
	rt.expnA = append(rt.expnA, a)
	rt.expnB = append(rt.expnB, b)
	return a, b
}

// compareInvocation expands an invocation of def (from session A) in both
// sessions and compares the results. depth > 0 marks invocations of
// macros generated by expansions.
func (rt *roundtrip) compareInvocation(krate base.CrateNum, defA *Def, callA base.Span, argsA syntax.TokenStream, depth int) {
	mA, errA := Compile(defA)
	defB := rt.decodeDef(rt.encodeDef(defA))
	mB, errB := Compile(defB)
	if (errA == nil) != (errB == nil) || errA != nil && errA.Error() != errB.Error() {
		rt.t.Fatalf("%s: compile results differ: %v / %v", defA.Name, errA, errB)
	}
	if errA != nil {
		return
	}
	argsB := rt.decodeStream(rt.encodeStream(argsA))
	if a, b := rt.describe(rt.envA, argsA), rt.describe(rt.envB, argsB); a != b {
		rt.t.Fatalf("argument roundtrip differs:\n%s\n%s", a, b)
	}
	eA, eB := rt.pairExpn(defA.Name, defA.Edition, callA, callA.Ctxt.OuterExpn())
	rt.envA.Crate, rt.envB.Crate = krate, krate
	outA, ruleA, errA := mA.Expand(rt.envA, eA, callA, argsA)
	outB, ruleB, errB := mB.Expand(rt.envB, eB, rt.mapSpan(callA), argsB)
	if depth == 0 {
		rt.nInvocs++
	} else {
		rt.nGenInvocs++
	}
	where := rt.loc(rt.envA, callA)
	if (errA == nil) != (errB == nil) {
		rt.t.Errorf("%s: %s!: one side failed: %v / %v", where, defA.Name, errA, errB)
		return
	}
	if errA != nil {
		rt.nFailed++
		if a, b := rt.describeErr(rt.envA, errA), rt.describeErr(rt.envB, errB); a != b {
			rt.t.Errorf("%s: %s!: errors differ:\n%s\n%s", where, defA.Name, a, b)
		}
		return
	}
	if ruleA != ruleB {
		rt.t.Errorf("%s: %s!: rule %d / %d", where, defA.Name, ruleA, ruleB)
	}
	if a, b := rt.describe(rt.envA, outA), rt.describe(rt.envB, outB); a != b {
		rt.t.Errorf("%s: %s!: expansions differ:\n%s", where, defA.Name, firstDiff(a, b))
		return
	}
	if depth < 2 {
		rt.generated(krate, outA, depth+1)
	}
}

// generated compiles the `macro_rules!` definitions in an expansion's
// output and expands the invocations of them in the same output.
func (rt *roundtrip) generated(krate base.CrateNum, ts syntax.TokenStream, depth int) {
	defs := make(map[string]*Def)
	var walk func(ts syntax.TokenStream)
	walk = func(ts syntax.TokenStream) {
		trees := ts.Trees()
		for i := 0; i < len(trees); i++ {
			tt := &trees[i]
			if tt.Group != nil {
				walk(tt.Group.Stream)
				continue
			}
			if !tt.Token.IsIdentNamed(syntax.KwMacroRules) || i+3 >= len(trees) || !isTok(&trees[i+1], syntax.TokBang) ||
				trees[i+2].Group != nil || !trees[i+2].Token.IsIdent() || trees[i+3].Group == nil {
				if tt.Token.IsIdent() && i+2 < len(trees) && isTok(&trees[i+1], syntax.TokBang) && trees[i+2].Group != nil {
					if d := defs[tt.Token.Name()]; d != nil {
						g := trees[i+2].Group
						rt.compareInvocation(krate, d, tt.Token.Span.To(g.DSpan.Entire()), g.Stream, depth)
						i += 2
					}
				}
				continue
			}
			g := trees[i+3].Group
			name := trees[i+2].Token.Name()
			defs[name] = &Def{Name: name, Span: tt.Token.Span.To(g.DSpan.Entire()), Body: g.Stream, MacroRules: true,
				Edition: base.Edition2024, Transparency: base.SemiOpaque}
			rt.nGenDefs++
			i += 3
		}
	}
	walk(ts)
}

// Encoding. Spans are written as (file, file-relative lo and hi, mark
// chain), with expansions as indices into the paired expansion lists.

func (rt *roundtrip) fileIndex(env *Env, p base.Pos) (int, *base.SourceFile) {
	f := env.Sess.SourceMap.File(p)
	if f == nil {
		rt.t.Fatalf("position %d in no file", p)
	}
	for i, rf := range rt.files {
		if rf.fileA == f || rf.fileB == f {
			return i, f
		}
	}
	rt.t.Fatalf("file %s not registered", f.Path)
	return 0, nil
}

func (rt *roundtrip) encodeSpan(w *codec.Writer, sp base.Span) {
	if sp.IsDummy() {
		w.Bool(false)
	} else {
		w.Bool(true)
		i, f := rt.fileIndex(rt.envA, sp.Lo)
		w.Int(i)
		w.Int(int(sp.Lo - f.Start))
		w.Int(int(sp.Hi - f.Start))
	}
	marks := sp.Ctxt.Marks()
	w.Int(len(marks))
	for _, m := range marks {
		idx, ok := rt.idxOf[m.Expn]
		if !ok {
			rt.t.Fatalf("mark of an unpaired expansion %v", m.Expn)
		}
		w.Int(idx)
		w.Byte(byte(m.Transparency))
	}
}

func (rt *roundtrip) decodeSpan(r *codec.Reader) base.Span {
	var sp base.Span
	if r.Bool() {
		f := rt.files[r.Int()].fileB
		sp.Lo = f.Start + base.Pos(r.Int())
		sp.Hi = f.Start + base.Pos(r.Int())
	}
	c := base.RootCtxt
	for n := r.Int(); n > 0; n-- {
		e := rt.expnB[r.Int()]
		c = rt.allocMark(c, e, base.Transparency(r.Byte()))
	}
	sp.Ctxt = c
	return sp
}

// allocMark re-creates one link of a recorded context chain, which is what
// importing a context from metadata produces. ApplyMark only equals that
// when it does not re-apply call-site marks (call sites outside macros
// 2.0); the result is checked.
func (rt *roundtrip) allocMark(parent base.SyntaxCtxt, e base.ExpnId, tr base.Transparency) base.SyntaxCtxt {
	c := parent.ApplyMark(e, tr)
	if c.Parent() != parent || c.OuterMark() != (base.Mark{Expn: e, Transparency: tr}) {
		rt.t.Fatalf("cannot re-create context %v + %v/%v with ApplyMark", parent.Marks(), e, tr)
	}
	return c
}

func (rt *roundtrip) mapSpan(sp base.Span) base.Span {
	var w codec.Writer
	rt.encodeSpan(&w, sp)
	return rt.decodeSpan(codec.NewReader(w.Bytes()))
}

func encodeMetaVarKind(w *codec.Writer, m syntax.MetaVarKind) {
	w.Byte(byte(m.Tag))
	w.Byte(byte(m.Pat))
	w.Byte(byte(m.Expr))
	w.Bool(m.CanBeginLiteralMaybeMinus)
	w.Bool(m.CanBeginStringLiteral)
	w.Bool(m.IsPath)
	w.Bool(m.HasMetaForm)
}

func decodeMetaVarKind(r *codec.Reader) syntax.MetaVarKind {
	return syntax.MetaVarKind{Tag: syntax.MetaVarTag(r.Byte()), Pat: syntax.NtPatKind(r.Byte()), Expr: syntax.NtExprKind(r.Byte()),
		CanBeginLiteralMaybeMinus: r.Bool(), CanBeginStringLiteral: r.Bool(), IsPath: r.Bool(), HasMetaForm: r.Bool()}
}

func (rt *roundtrip) encodeStream(ts syntax.TokenStream) []byte {
	var w codec.Writer
	rt.encodeTrees(&w, ts)
	return w.Bytes()
}

func (rt *roundtrip) decodeStream(b []byte) syntax.TokenStream {
	return rt.decodeTrees(codec.NewReader(b))
}

func (rt *roundtrip) encodeTrees(w *codec.Writer, ts syntax.TokenStream) {
	w.Int(ts.Len())
	for _, tt := range ts.Trees() {
		if g := tt.Group; g != nil {
			w.Byte(1)
			w.Byte(byte(g.Delim.Kind))
			w.Bool(g.Delim.Origin.ProcMacro)
			encodeMetaVarKind(w, g.Delim.Origin.MetaVar)
			rt.encodeSpan(w, g.DSpan.Open)
			rt.encodeSpan(w, g.DSpan.Close)
			w.Byte(byte(g.Spacing.Open))
			w.Byte(byte(g.Spacing.Close))
			rt.encodeTrees(w, g.Stream)
			continue
		}
		w.Byte(0)
		tok := tt.Token
		w.Byte(byte(tok.Kind))
		w.Byte(byte(tt.Spacing))
		rt.encodeSpan(w, tok.Span)
		switch tok.Kind {
		case syntax.TokIdent, syntax.TokLifetime:
			w.String(tok.Name())
			w.Byte(byte(tok.IdentKind()))
			w.Bool(tok.IsInterpolated())
			if tok.IsInterpolated() {
				rt.encodeSpan(w, tok.UninterpolatedSpan())
			}
		case syntax.TokLiteral:
			l := tok.Lit()
			w.Byte(byte(l.Kind))
			w.Byte(l.N)
			w.String(l.Symbol)
			w.String(l.Suffix)
		case syntax.TokDocComment:
			ck, st, text := tok.DocComment()
			w.Byte(byte(ck))
			w.Byte(byte(st))
			w.String(text)
		case syntax.TokOpenInvisible, syntax.TokCloseInvisible:
			rt.t.Fatalf("invisible delimiter token outside a group")
		}
	}
}

func (rt *roundtrip) decodeTrees(r *codec.Reader) syntax.TokenStream {
	n := r.Int()
	trees := make([]syntax.TokenTree, 0, n)
	for range n {
		if r.Byte() == 1 {
			delim := syntax.Delimiter{Kind: syntax.DelimKind(r.Byte())}
			delim.Origin.ProcMacro = r.Bool()
			delim.Origin.MetaVar = decodeMetaVarKind(r)
			ds := syntax.DelimSpan{Open: rt.decodeSpan(r), Close: rt.decodeSpan(r)}
			sp := syntax.DelimSpacing{Open: syntax.Spacing(r.Byte()), Close: syntax.Spacing(r.Byte())}
			trees = append(trees, syntax.NewDelimitedTree(ds, sp, delim, rt.decodeTrees(r)))
			continue
		}
		kind := syntax.TokenKind(r.Byte())
		spacing := syntax.Spacing(r.Byte())
		sp := rt.decodeSpan(r)
		var tok syntax.Token
		switch kind {
		case syntax.TokIdent, syntax.TokLifetime:
			name := r.String()
			ik := syntax.IdentKind(r.Byte())
			switch {
			case r.Bool():
				id := base.Ident{Name: name, Span: rt.decodeSpan(r)}
				if kind == syntax.TokIdent {
					tok = syntax.NewNtIdentToken(id, ik).WithSpan(sp)
				} else {
					tok = syntax.NewNtLifetimeToken(id, ik).WithSpan(sp)
				}
			case kind == syntax.TokIdent:
				tok = syntax.NewIdentToken(name, ik, sp)
			default:
				tok = syntax.NewLifetimeToken(name, ik, sp)
			}
		case syntax.TokLiteral:
			l := syntax.Lit{Kind: syntax.LitKind(r.Byte()), N: r.Byte()}
			l.Symbol = r.String()
			l.Suffix = r.String()
			tok = syntax.NewLitToken(l, sp)
		case syntax.TokDocComment:
			ck, st := syntax.CommentKind(r.Byte()), syntax.AttrStyle(r.Byte())
			tok = syntax.NewDocCommentToken(ck, st, r.String(), sp)
		default:
			tok = syntax.NewToken(kind, sp)
		}
		trees = append(trees, syntax.TokenTree{Token: tok, Spacing: spacing})
	}
	return syntax.NewTokenStream(trees)
}

func (rt *roundtrip) encodeDef(d *Def) []byte {
	var w codec.Writer
	w.String(d.Name)
	rt.encodeSpan(&w, d.Span)
	w.Bool(d.MacroRules)
	w.Byte(byte(d.Edition))
	w.Byte(byte(d.Transparency))
	w.Bool(d.LocalInnerMacros)
	rt.encodeTrees(&w, d.Body)
	return w.Bytes()
}

func (rt *roundtrip) decodeDef(b []byte) *Def {
	r := codec.NewReader(b)
	d := &Def{Name: r.String(), Span: rt.decodeSpan(r), MacroRules: r.Bool(), Edition: base.Edition(r.Byte()),
		Transparency: base.Transparency(r.Byte()), LocalInnerMacros: r.Bool()}
	d.Body = rt.decodeTrees(r)
	return d
}

// Comparison: a session-independent rendering of token streams.

func (rt *roundtrip) descSpan(env *Env, sb *strings.Builder, sp base.Span) {
	if sp.IsDummy() {
		sb.WriteString("dummy")
	} else {
		i, f := rt.fileIndex(env, sp.Lo)
		fmt.Fprintf(sb, "f%d:%d-%d", i, sp.Lo-f.Start, sp.Hi-f.Start)
	}
	for _, m := range sp.Ctxt.Marks() {
		idx, ok := rt.idxOf[m.Expn]
		if !ok {
			fmt.Fprintf(sb, "/unpaired%v", m.Expn)
			continue
		}
		fmt.Fprintf(sb, "/e%d.%d", idx, m.Transparency)
	}
}

func (rt *roundtrip) describe(env *Env, ts syntax.TokenStream) string {
	var sb strings.Builder
	var walk func(ts syntax.TokenStream)
	walk = func(ts syntax.TokenStream) {
		for _, tt := range ts.Trees() {
			if g := tt.Group; g != nil {
				fmt.Fprintf(&sb, "open %d %+v sp%d/%d ", g.Delim.Kind, g.Delim.Origin, g.Spacing.Open, g.Spacing.Close)
				rt.descSpan(env, &sb, g.DSpan.Open)
				sb.WriteString(" ")
				rt.descSpan(env, &sb, g.DSpan.Close)
				sb.WriteString("\n")
				walk(g.Stream)
				sb.WriteString("close\n")
				continue
			}
			tok := tt.Token
			fmt.Fprintf(&sb, "%q k%d s%d ", syntax.TokenKindString(tok), tok.Kind, tt.Spacing)
			rt.descSpan(env, &sb, tok.Span)
			if tok.IsInterpolated() {
				sb.WriteString(" nt ")
				rt.descSpan(env, &sb, tok.UninterpolatedSpan())
			}
			if tok.Kind == syntax.TokIdent || tok.Kind == syntax.TokLifetime {
				fmt.Fprintf(&sb, " ik%d", tok.IdentKind())
			}
			sb.WriteString("\n")
		}
	}
	walk(ts)
	return sb.String()
}

func (rt *roundtrip) describeErr(env *Env, err error) string {
	var sb strings.Builder
	sb.WriteString(err.Error())
	var sp base.Span
	switch e := err.(type) {
	case *MatchError:
		sp = e.Span
	case *Error:
		sp = e.Span
	case *syntax.ParseError:
		sp = e.Span
	default:
		return sb.String()
	}
	sb.WriteString(" @ ")
	rt.descSpan(env, &sb, sp)
	return sb.String()
}

func (rt *roundtrip) loc(env *Env, sp base.Span) string {
	sp = sp.SourceCallsite()
	if f := env.Sess.SourceMap.File(sp.Lo); f != nil {
		l, c := f.LineCol(sp.Lo)
		return fmt.Sprintf("%s:%d:%d", f.Path, l, c)
	}
	return "?"
}

func firstDiff(a, b string) string {
	la, lb := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := 0; i < len(la) || i < len(lb); i++ {
		var x, y string
		if i < len(la) {
			x = la[i]
		}
		if i < len(lb) {
			y = lb[i]
		}
		if x != y {
			return fmt.Sprintf("line %d:\nA: %s\nB: %s", i, x, y)
		}
	}
	return "(equal)"
}
