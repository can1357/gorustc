package procmacro

import (
	"encoding/gob"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// Recording of real invocations for replay benchmarks: with
// GORUSTC_PROCMACRO_RECORD=<dir> every session writes its invocations, in
// order, to <dir>/session-<pid>-<n>.gob when it is closed (stateless
// pooled expansions go to session-<pid>-shared.gob at pool close). A
// recording holds the requests' token streams with their spans, the
// descriptions of the source files those spans point into (so a replay can
// rebuild a source map with the same positions and answer the server's
// sub-requests the same way), the hygiene answers given, and the outputs.

// recording is the on-disk form of one session.
type recording struct {
	Invocations []recInvocation
	Files       []recFile
	Parents     map[base.Span]recParent
	Sources     map[base.Span]base.Span
}

type recParent struct {
	Span base.Span
	OK   bool
}

type recInvocation struct {
	Lib, Macro       string
	Kind             MacroKind
	Env              []EnvVar
	Cwd              string
	Def, Call, Mixed base.Span
	Input, Attr      []recTree
	Output           []recTree
	Err              string
}

type recFile struct {
	Path, Name     string
	Start          base.Pos
	Len            uint32
	LineStarts     []uint32
	MultiByteChars []base.MultiByteChar
	ContentHash    [32]byte
	Edition        base.Edition
	Krate          base.CrateNum
}

type recTree struct {
	Tok     recTok
	Spacing syntax.Spacing
	Group   *recGroup
}

type recTok struct {
	Kind   syntax.TokenKind
	Name   string // ident, lifetime, doc comment text
	IK     syntax.IdentKind
	Lit    syntax.Lit
	CK     syntax.CommentKind
	Style  syntax.AttrStyle
	Span   base.Span
	Origin syntax.InvisibleOrigin
	// Interp marks an interpolated identifier or lifetime; NtSpan is then
	// the identifier's own span.
	Interp bool
	NtSpan base.Span
}

type recGroup struct {
	Delim   syntax.Delimiter
	DSpan   syntax.DelimSpan
	Spacing syntax.DelimSpacing
	Trees   []recTree
}

func toRec(s syntax.TokenStream) []recTree {
	trees := s.Trees()
	out := make([]recTree, len(trees))
	for i := range trees {
		tt := &trees[i]
		if g := tt.Group; g != nil {
			out[i].Group = &recGroup{Delim: g.Delim, DSpan: g.DSpan, Spacing: g.Spacing, Trees: toRec(g.Stream)}
			continue
		}
		t := tt.Token
		r := recTok{Kind: t.Kind, Span: t.Span}
		switch t.Kind {
		case syntax.TokIdent, syntax.TokLifetime:
			r.Name, r.IK = t.Name(), t.IdentKind()
			if t.IsInterpolated() {
				r.Interp, r.NtSpan = true, t.UninterpolatedSpan()
			}
		case syntax.TokLiteral:
			r.Lit = t.Lit()
		case syntax.TokDocComment:
			r.CK, r.Style, r.Name = t.DocComment()
		}
		out[i] = recTree{Tok: r, Spacing: tt.Spacing}
	}
	return out
}

func fromRec(rs []recTree) syntax.TokenStream {
	out := make([]syntax.TokenTree, len(rs))
	for i := range rs {
		r := &rs[i]
		if g := r.Group; g != nil {
			out[i] = syntax.NewDelimitedTree(g.DSpan, g.Spacing, g.Delim, fromRec(g.Trees))
			continue
		}
		t := r.Tok
		var tok syntax.Token
		switch t.Kind {
		case syntax.TokIdent:
			if t.Interp {
				tok = syntax.NewNtIdentToken(base.Ident{Name: t.Name, Span: t.NtSpan}, t.IK).WithSpan(t.Span)
			} else {
				tok = syntax.NewIdentToken(t.Name, t.IK, t.Span)
			}
		case syntax.TokLifetime:
			if t.Interp {
				tok = syntax.NewNtLifetimeToken(base.Ident{Name: t.Name, Span: t.NtSpan}, t.IK).WithSpan(t.Span)
			} else {
				tok = syntax.NewLifetimeToken(t.Name, t.IK, t.Span)
			}
		case syntax.TokLiteral:
			tok = syntax.NewLitToken(t.Lit, t.Span)
		case syntax.TokDocComment:
			tok = syntax.NewDocCommentToken(t.CK, t.Style, t.Name, t.Span)
		default:
			tok = syntax.NewToken(t.Kind, t.Span)
		}
		out[i] = syntax.TokenTree{Token: tok, Spacing: r.Spacing}
	}
	return syntax.NewTokenStream(out)
}

type poolRecorder struct {
	dir string
	seq atomic.Int64

	mu         sync.Mutex
	sharedRec  *sessionRecorder
	sharedName string
}

func newPoolRecorder() *poolRecorder {
	dir := os.Getenv("GORUSTC_PROCMACRO_RECORD")
	if dir == "" {
		return nil
	}
	os.MkdirAll(dir, 0o755)
	return &poolRecorder{dir: dir}
}

func (p *poolRecorder) newSession() *sessionRecorder {
	if p == nil {
		return nil
	}
	name := fmt.Sprintf("session-%d-%d.gob", os.Getpid(), p.seq.Add(1))
	return &sessionRecorder{path: filepath.Join(p.dir, name)}
}

func (p *poolRecorder) shared() *sessionRecorder {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sharedRec == nil {
		p.sharedRec = &sessionRecorder{path: filepath.Join(p.dir, fmt.Sprintf("session-%d-shared.gob", os.Getpid()))}
	}
	return p.sharedRec
}

func (p *poolRecorder) flushShared() {
	if p == nil {
		return
	}
	p.mu.Lock()
	r := p.sharedRec
	p.mu.Unlock()
	r.flush()
}

// sessionRecorder collects one session's invocations.
type sessionRecorder struct {
	path  string
	mu    sync.Mutex
	rec   recording
	files map[*base.SourceFile]bool
}

func (r *sessionRecorder) add(l *Library, req *ExpandRequest, codec *spanCodec, res *ExpandResult, err error) {
	inv := recInvocation{
		Lib: l.path, Macro: req.Macro, Kind: req.Kind, Env: req.Env, Cwd: req.Cwd,
		Def: req.DefSite, Call: req.CallSite, Mixed: req.MixedSite,
		Input: toRec(req.Input), Attr: toRec(req.Attr), Output: toRec(res.Output),
	}
	if err != nil {
		inv.Err = err.Error()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rec.Invocations = append(r.rec.Invocations, inv)
	if req.Sources == nil {
		return
	}
	files := append([]*base.SourceFile(nil), codec.files...)
	for _, sp := range []base.Span{req.CallSite, req.DefSite, req.MixedSite} {
		if f := req.Sources.File(sp.Lo); f != nil {
			files = append(files, f)
		}
	}
	if r.files == nil {
		r.files = make(map[*base.SourceFile]bool)
	}
	for _, f := range files {
		if r.files[f] {
			continue
		}
		r.files[f] = true
		r.rec.Files = append(r.rec.Files, recFile{
			Path: f.Path, Name: f.Name, Start: f.Start, Len: uint32(f.Len()), LineStarts: f.LineStarts(),
			MultiByteChars: f.MultiByteChars(), ContentHash: f.ContentHash(), Edition: f.Edition, Krate: f.Krate,
		})
	}
}

// wrapResolver records the hygiene answers given to the server.
func (r *sessionRecorder) wrapResolver(res SpanResolver) SpanResolver {
	if res == nil {
		return nil
	}
	return &recResolver{r: r, inner: res}
}

type recResolver struct {
	r     *sessionRecorder
	inner SpanResolver
}

func (rr *recResolver) ParentCallsite(sp base.Span) (base.Span, bool) {
	p, ok := rr.inner.ParentCallsite(sp)
	rr.r.mu.Lock()
	if rr.r.rec.Parents == nil {
		rr.r.rec.Parents = make(map[base.Span]recParent)
	}
	rr.r.rec.Parents[sp] = recParent{p, ok}
	rr.r.mu.Unlock()
	return p, ok
}

func (rr *recResolver) SourceCallsite(sp base.Span) base.Span {
	p := rr.inner.SourceCallsite(sp)
	rr.r.mu.Lock()
	if rr.r.rec.Sources == nil {
		rr.r.rec.Sources = make(map[base.Span]base.Span)
	}
	rr.r.rec.Sources[sp] = p
	rr.r.mu.Unlock()
	return p
}

// flush writes the recording; sessions without invocations write nothing.
func (r *sessionRecorder) flush() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.rec.Invocations) == 0 {
		return
	}
	f, err := os.Create(r.path)
	if err != nil {
		return
	}
	defer f.Close()
	gob.NewEncoder(f).Encode(&r.rec)
}
