package procmacro

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// Test-only purity entries for the test proc-macro crate, loaded under
// fake crate names.
func init() {
	purityTable = append(purityTable,
		purityEntry{crate: "pmtest_stateful", min: v(1, 0, 0), max: v(2, 0, 0), class: PurityStateful,
			env: []string{"PM_TEST_VAR"}, bodyInsensitive: []string{"register"}},
		purityEntry{crate: "pmtest_pure", min: v(1, 0, 0), max: v(2, 0, 0), class: PurityPure, env: []string{"PM_TEST_VAR"}},
	)
}

func TestClassOf(t *testing.T) {
	for _, c := range []struct {
		crate, version string
		want           PurityClass
	}{
		{"serde_derive", "1.0.229", PurityPure},
		{"serde-derive", "1.0.0", PurityPure},
		{"serde_derive", "2.0.0", PurityUncached},
		{"napi-derive", "3.7.2", PurityStateful},
		{"napi_derive", "2.16.0", PurityUncached},
		{"pest_derive", "2.9.2", PurityUncached},
		{"my_local_macros", "", PurityUncached},
		{"thiserror-impl", "2.0.21", PurityPure},
		{"thiserror-impl", "1.0.69", PurityPure},
	} {
		if got, _ := ClassOf(c.crate, c.version); got != c.want {
			t.Errorf("ClassOf(%s, %s) = %v, want %v", c.crate, c.version, got, c.want)
		}
	}
	if _, env := ClassOf("clap_derive", "4.6.9"); len(env) != 1 || env[0] != "CARGO_PKG_NAME" {
		t.Errorf("clap_derive env %v", env)
	}
	lookup := func(k string) string {
		if k == "NAPI_TYPE_DEF_TMP_FOLDER" {
			return "/tmp/x"
		}
		return ""
	}
	if c, _ := ClassOfEnv("napi_derive", "3.7.2", lookup); c != PurityUncached {
		t.Errorf("napi with typedef output: %v", c)
	}
	if !BodyInsensitive("napi-derive", "3.7.2", "napi") || BodyInsensitive("napi-derive", "3.7.2", "module_init") || BodyInsensitive("serde_derive", "1.0.229", "Serialize") {
		t.Error("BodyInsensitive")
	}
}

// testKey hashes what the test treats as an invocation's identity: macro,
// kind, token text and spans. masked leaves out the body group of a `fn`.
func testKey(req *ExpandRequest, masked bool) [32]byte {
	h := sha256.New()
	fmt.Fprintf(h, "%s/%d/", req.Macro, req.Kind)
	var write func(s syntax.TokenStream, top bool)
	write = func(s syntax.TokenStream, top bool) {
		trees := s.Trees()
		for i := range trees {
			tt := &trees[i]
			if g := tt.Group; g != nil {
				if masked && top && i == len(trees)-1 && g.Delim == syntax.Brace {
					fmt.Fprint(h, "<body>")
					continue
				}
				fmt.Fprintf(h, "(%d %v", g.Delim.Kind, g.DSpan)
				write(g.Stream, false)
				fmt.Fprint(h, ")")
				continue
			}
			fmt.Fprintf(h, "%q %v %d|", syntax.TokenKindString(tt.Token), tt.Token.Span, tt.Spacing)
		}
	}
	write(req.Input, true)
	fmt.Fprint(h, "#")
	write(req.Attr, false)
	var k [32]byte
	copy(k[:], h.Sum(nil))
	return k
}

// fnSplicer splices `fn` bodies (the last top-level brace group of the
// input) as expand does for body-insensitive attribute macros.
type fnSplicer struct{ cur syntax.TokenStream }

func bodyOf(s syntax.TokenStream) *syntax.TokenTree {
	if n := s.Len(); n > 0 {
		if tt := s.Get(n - 1); tt.Group != nil && tt.Group.Delim == syntax.Brace {
			return tt
		}
	}
	return nil
}

func (f fnSplicer) Check(input, output syntax.TokenStream) bool {
	b := bodyOf(input)
	return b != nil && len(FindBodies(output, []*syntax.Delimited{b.Group})) > 0
}

func (f fnSplicer) Splice(cachedInput, cachedOutput syntax.TokenStream) (syntax.TokenStream, bool) {
	old, cur := bodyOf(cachedInput), bodyOf(f.cur)
	if old == nil || cur == nil {
		return syntax.TokenStream{}, false
	}
	ms := FindBodies(cachedOutput, []*syntax.Delimited{old.Group})
	if len(ms) == 0 {
		return syntax.TokenStream{}, false
	}
	out, err := SpliceBodies(cachedOutput, ms, []*syntax.Delimited{cur.Group})
	return out, err == nil
}

// withBody returns req with the body group of its `fn` input replaced.
func withBody(req ExpandRequest, body *syntax.TokenTree) ExpandRequest {
	trees := append([]syntax.TokenTree(nil), req.Input.Trees()...)
	trees[len(trees)-1] = *body
	req.Input = syntax.NewTokenStream(trees)
	req.Splice, req.Key, req.MaskedKey = nil, [32]byte{}, [32]byte{}
	return keyed(req, true)
}

// methodBodies returns the brace groups directly inside the body of an
// `impl` item: its method bodies.
func methodBodies(in syntax.TokenStream) []*syntax.Delimited {
	b := bodyOf(in)
	if b == nil {
		return nil
	}
	var out []*syntax.Delimited
	for i := range b.Group.Stream.Trees() {
		if g := b.Group.Stream.Get(i).Group; g != nil && g.Delim == syntax.Brace {
			out = append(out, g)
		}
	}
	return out
}

// implSplicer splices all method bodies of an `impl` (multi-hole).
type implSplicer struct{ cur syntax.TokenStream }

func (f implSplicer) Check(input, output syntax.TokenStream) bool {
	bs := methodBodies(input)
	seen := map[int]bool{}
	for _, m := range FindBodies(output, bs) {
		seen[m.Body] = true
	}
	return len(bs) > 0 && len(seen) == len(bs)
}

func (f implSplicer) Splice(cachedInput, cachedOutput syntax.TokenStream) (syntax.TokenStream, bool) {
	old, cur := methodBodies(cachedInput), methodBodies(f.cur)
	if len(old) != len(cur) || len(old) == 0 {
		return syntax.TokenStream{}, false
	}
	out, err := SpliceBodies(cachedOutput, FindBodies(cachedOutput, old), cur)
	return out, err == nil
}

// implKey hashes an impl invocation with its method bodies left out.
func implKey(req *ExpandRequest) [32]byte {
	b := bodyOf(req.Input)
	var trees []syntax.TokenTree
	for i := range b.Group.Stream.Trees() {
		tt := *b.Group.Stream.Get(i)
		if tt.Group != nil && tt.Group.Delim == syntax.Brace {
			tt = syntax.TokenAlone(syntax.NewIdentToken("__body", syntax.IdentNormal, base.Span{}))
		}
		trees = append(trees, tt)
	}
	all := append([]syntax.TokenTree(nil), req.Input.Trees()...)
	all[len(all)-1] = syntax.NewDelimitedTree(b.Group.DSpan, b.Group.Spacing, b.Group.Delim, syntax.NewTokenStream(trees))
	r := *req
	r.Input = syntax.NewTokenStream(all)
	return testKey(&r, false)
}

// keyed fills in a request's keys and splicer like expand would.
func keyed(req ExpandRequest, bodyInsensitive bool) ExpandRequest {
	req.Key = testKey(&req, false)
	if bodyInsensitive {
		req.MaskedKey = testKey(&req, true)
		req.Splice = fnSplicer{cur: req.Input}
	}
	return req
}

func registerReqs(t *testing.T, sm *base.SourceMap, src string) []ExpandRequest {
	t.Helper()
	var reqs []ExpandRequest
	for i, item := range strings.Split(src, "\n") {
		if item == "" {
			continue
		}
		_, in := newTestFile(t, sm, fmt.Sprintf("/src/f%d.rs", i), item)
		cs := in.Span()
		reqs = append(reqs, keyed(ExpandRequest{Macro: "register", Kind: MacroAttr, Input: in, CallSite: cs, DefSite: cs, MixedSite: cs,
			Env: []EnvVar{{"PM_TEST_VAR", "v"}}}, true))
	}
	return reqs
}

func expandAll(t *testing.T, lib *Library, s *Session, reqs []ExpandRequest) ([]syntax.TokenStream, []bool) {
	t.Helper()
	var outs []syntax.TokenStream
	var replayed []bool
	for _, r := range reqs {
		res, err := lib.ExpandIn(s, r)
		if err != nil {
			t.Fatal(err)
		}
		outs = append(outs, res.Output)
		replayed = append(replayed, res.Replayed)
	}
	return outs, replayed
}

func statefulLib(t *testing.T) (*Pool, *Library) {
	p, lib := newTestPool(t, 1, PoolOptions{})
	lib.SetIdentity("pmtest-stateful", "1.0.0")
	if c, _ := lib.Class(); c != PurityStateful {
		t.Fatalf("class %v", c)
	}
	return p, lib
}

func TestReplayLog(t *testing.T) {
	p, lib := statefulLib(t)
	src := "fn a() { 1 }\nfn b(x: u8) { x + 1 }\nfn c() { }\n"
	sm := base.NewSourceMap()
	reqs := registerReqs(t, sm, src)

	// From scratch; record the log.
	s0 := p.NewSession()
	outs0, rep0 := expandAll(t, lib, s0, reqs)
	log := s0.Log()
	s0.Close()
	if rep0[0] || len(log.Libs) != 1 || len(log.Libs[0].Entries) != 3 || !log.Libs[0].Entries[1].Masked {
		t.Fatalf("log %+v replayed %v", log, rep0)
	}
	if !strings.Contains(outs0[2].String(), "__REG_c_2") {
		t.Fatalf("output %s", outs0[2])
	}

	// Determinism: a second fresh session gives the same outputs.
	s1 := p.NewSession()
	outs1, _ := expandAll(t, lib, s1, reqs)
	s1.Close()
	for i := range outs0 {
		if !streamsEqual(outs0[i], outs1[i]) {
			t.Errorf("fresh sessions differ at %d: %s vs %s", i, outs0[i], outs1[i])
		}
	}

	// Unchanged inputs: everything served from the log, no process.
	s2 := p.NewSessionWithLog(log, false)
	outs2, rep2 := expandAll(t, lib, s2, reqs)
	if s2.pid() != 0 || !rep2[0] || !rep2[1] || !rep2[2] {
		t.Errorf("unchanged: pid %d replayed %v", s2.pid(), rep2)
	}
	for i := range outs0 {
		if !streamsEqual(outs0[i], outs2[i]) {
			t.Errorf("served output %d differs", i)
		}
	}
	if l2 := s2.Log(); len(l2.Libs) != 1 || len(l2.Libs[0].Entries) != 3 {
		t.Errorf("re-logged %+v", l2)
	}
	s2.Close()

	// Body-only edit of b: spliced, equal to a from-scratch run.
	sm2 := base.NewSourceMap()
	_, newBody := newTestFile(t, sm2, "/src/body.rs", "{ x * 2 + 7 }")
	edited := append([]ExpandRequest(nil), reqs...)
	edited[1] = withBody(reqs[1], newBody.Get(0))
	scratch := p.NewSession()
	want, _ := expandAll(t, lib, scratch, edited)
	scratch.Close()
	s3 := p.NewSessionWithLog(log, false)
	got, rep3 := expandAll(t, lib, s3, edited)
	if s3.pid() != 0 || !rep3[1] {
		t.Errorf("body edit: pid %d replayed %v", s3.pid(), rep3)
	}
	for i := range want {
		if !streamsEqual(want[i], got[i]) {
			t.Errorf("body edit splice %d: got %s, want %s", i, got[i], want[i])
		}
	}
	s3.Close()

	// Signature edit of b: a served, then the prefix re-run, b and c live.
	sm3 := base.NewSourceMap()
	sig := registerReqs(t, sm3, "fn a() { 1 }\nfn bb(x: u8) { x + 1 }\nfn c() { }\n")
	sig[0] = reqs[0]
	scratch = p.NewSession()
	want, _ = expandAll(t, lib, scratch, sig)
	scratch.Close()
	s4 := p.NewSessionWithLog(log, false)
	got, rep4 := expandAll(t, lib, s4, sig)
	if !rep4[0] || rep4[1] || rep4[2] || s4.pid() == 0 {
		t.Errorf("signature edit: replayed %v pid %d", rep4, s4.pid())
	}
	for i := range want {
		if !streamsEqual(want[i], got[i]) {
			t.Errorf("signature edit %d: got %s, want %s", i, got[i], want[i])
		}
	}
	s4.Close()

	// Verify mode runs everything and agrees.
	s5 := p.NewSessionWithLog(log, true)
	_, rep5 := expandAll(t, lib, s5, reqs)
	if rep5[0] || s5.pid() == 0 {
		t.Errorf("verify: replayed %v", rep5)
	}
	s5.Close()

	// A different environment disables reuse.
	envReqs := append([]ExpandRequest(nil), reqs...)
	for i := range envReqs {
		envReqs[i].Env = []EnvVar{{"PM_TEST_VAR", "other"}}
	}
	s6 := p.NewSessionWithLog(log, false)
	_, rep6 := expandAll(t, lib, s6, envReqs)
	if rep6[0] {
		t.Errorf("env change: replayed %v", rep6)
	}
	s6.Close()
}

func TestReplayDivergence(t *testing.T) {
	p, lib := statefulLib(t)
	mk := func(name string) ExpandRequest {
		return keyed(ExpandRequest{Macro: "entropy", Kind: MacroBang, Input: identTS(name)}, false)
	}
	reqs := []ExpandRequest{mk("x"), mk("y")}
	s0 := p.NewSession()
	expandAll(t, lib, s0, reqs)
	log := s0.Log()
	s0.Close()
	// Invocation 0 served, invocation 1 changed: re-running 0 gives a new
	// timestamp.
	s1 := p.NewSessionWithLog(log, false)
	defer s1.Close()
	if _, err := lib.ExpandIn(s1, reqs[0]); err != nil {
		t.Fatal(err)
	}
	_, err := lib.ExpandIn(s1, mk("z"))
	var rd *ReplayDivergence
	if !errors.As(err, &rd) || rd.Index != 0 {
		t.Fatalf("divergence: %v", err)
	}
	// Verify mode reports it at the first invocation.
	s2 := p.NewSessionWithLog(log, true)
	defer s2.Close()
	if _, err := lib.ExpandIn(s2, reqs[0]); !errors.As(err, &rd) {
		t.Errorf("verify: %v", err)
	}
}

func TestPureRouting(t *testing.T) {
	p, lib := newTestPool(t, 1, PoolOptions{})
	lib.SetIdentity("pmtest_pure", "1.2.0")
	s := p.NewSession()
	defer s.Close()
	sm := base.NewSourceMap()
	f := sm.AddFile("/src/x.rs", []byte("env_info!(a)"), 0, base.Edition2021)
	cs := base.Span{Lo: f.Start, Hi: f.End()}
	in := syntax.TokenStreamAlone(syntax.NewIdentToken("a", syntax.IdentNormal, base.Span{Lo: f.Start + 10, Hi: f.Start + 11}))
	res, err := lib.ExpandIn(s, ExpandRequest{Macro: "env_info", Kind: MacroBang, Input: in, CallSite: cs, DefSite: cs, MixedSite: cs, Sources: sm,
		Env: []EnvVar{{"PM_TEST_VAR", "listed"}}, Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Output.String(), "var=listed") {
		t.Errorf("listed variable not passed: %s", res.Output)
	}
	if s.pid() != 0 {
		t.Error("pure expansion started a session process")
	}

	// ExpandBatch mixes pure (shared servers) and session invocations.
	items := []BatchItem{
		{lib, ExpandRequest{Macro: "reverse", Kind: MacroBang, Input: identTS("p")}},
	}
	for range 5 {
		items = append(items, BatchItem{lib, ExpandRequest{Macro: "stringify_pm", Kind: MacroBang, Input: identTS("q")}})
	}
	for i, br := range s.ExpandBatch(items) {
		if br.Err != nil {
			t.Errorf("batch %d: %v", i, br.Err)
		}
	}
}

// TestNapiSplice uses the recorded napi-derive session of the pi_natives
// crate (PROCMACRO_REPLAY): a body edit in one `#[napi]` fn is spliced, and
// the whole sequence equals a from-scratch run of the edited inputs.
func TestNapiSplice(t *testing.T) {
	var rs *replaySession
	for _, s := range loadReplays(t) {
		n := 0
		for _, inv := range s.invs {
			if strings.Contains(inv.Lib, "napi_derive") {
				n++
			}
		}
		if n > 100 {
			rs = s
			break
		}
	}
	if rs == nil {
		t.Skip("no napi session recorded")
	}
	p := NewPoolWithOptions(serverPath(), 1, PoolOptions{Env: testEnv(), MaxProcesses: 8})
	defer p.Close()
	var lib *Library
	var reqs []ExpandRequest
	var libs []*Library
	edit, editImpl := -1, -1
	for i := range rs.invs {
		l, err := p.Load(rs.invs[i].Lib)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(rs.invs[i].Lib, "napi_derive") {
			l.SetIdentity("napi-derive", "3.7.2")
			lib = l
		}
		req := rs.request(i)
		pre := ""
		if bodyOf(req.Input) != nil {
			pre = " " + req.Input.Slice(0, req.Input.Len()-1).String() + " "
		}
		bi := req.Macro == "napi" && strings.Contains(pre, " fn ")
		isImpl := req.Macro == "napi" && strings.Contains(pre, " impl ") && len(methodBodies(req.Input)) > 0
		req = keyed(req, bi)
		if isImpl {
			req.MaskedKey = implKey(&req)
			req.Splice = implSplicer{cur: req.Input}
		}
		if bi && edit < 0 && i > 50 && bodyOf(req.Input).Group.Stream.Len() > 3 {
			edit = len(reqs)
		}
		reqs = append(reqs, req)
		libs = append(libs, l)
	}
	if lib == nil || edit < 0 {
		t.Skip("no editable napi fn")
	}
	run := func(s *Session, rq []ExpandRequest) ([]syntax.TokenStream, int) {
		var outs []syntax.TokenStream
		replayed := 0
		for i := range rq {
			res, err := libs[i].ExpandIn(s, rq[i])
			if err != nil {
				t.Fatalf("invocation %d: %v", i, err)
			}
			if res.Replayed {
				replayed++
			}
			outs = append(outs, res.Output)
		}
		return outs, replayed
	}
	s0 := p.NewSession()
	run(s0, reqs)
	log := s0.Log()
	s0.Close()
	masked := 0
	for _, e := range log.Libs[0].Entries {
		if e.Masked {
			masked++
		}
	}
	t.Logf("log: %d napi entries, %d with body-masked keys", len(log.Libs[0].Entries), masked)
	// Pick an impl whose live output kept every method body.
	ni := 0
	for i := range reqs {
		if libs[i] != lib {
			continue
		}
		e := log.Libs[0].Entries[ni]
		ni++
		if editImpl < 0 && e.Masked && i > edit {
			if _, ok := reqs[i].Splice.(implSplicer); ok && len(methodBodies(reqs[i].Input)) > 2 {
				editImpl = i
			}
		}
	}

	// Edit the body: replace its tokens by `{ 42 }` with the body's spans.
	old := bodyOf(reqs[edit].Input)
	body := syntax.NewDelimitedTree(old.Group.DSpan, old.Group.Spacing, syntax.Brace,
		syntax.TokenStreamAlone(syntax.NewLitToken(syntax.Lit{Kind: syntax.LitInteger, Symbol: "42"}, old.Group.DSpan.Open)))
	edited := append([]ExpandRequest(nil), reqs...)
	edited[edit] = withBody(reqs[edit], &body)
	if editImpl >= 0 {
		// Edit the second method body of an impl the same way.
		ir := reqs[editImpl]
		ob := bodyOf(ir.Input)
		mtrees := append([]syntax.TokenTree(nil), ob.Group.Stream.Trees()...)
		nth := 0
		for j := range mtrees {
			if g := mtrees[j].Group; g != nil && g.Delim == syntax.Brace {
				if nth == 1 {
					mtrees[j] = syntax.NewDelimitedTree(g.DSpan, g.Spacing, g.Delim,
						syntax.TokenStreamAlone(syntax.NewLitToken(syntax.Lit{Kind: syntax.LitInteger, Symbol: "7"}, g.DSpan.Open)))
				}
				nth++
			}
		}
		all := append([]syntax.TokenTree(nil), ir.Input.Trees()...)
		all[len(all)-1] = syntax.NewDelimitedTree(ob.Group.DSpan, ob.Group.Spacing, ob.Group.Delim, syntax.NewTokenStream(mtrees))
		ir.Input = syntax.NewTokenStream(all)
		ir.Key = testKey(&ir, false)
		ir.MaskedKey = implKey(&ir)
		ir.Splice = implSplicer{cur: ir.Input}
		edited[editImpl] = ir
	}

	scratch := p.NewSession()
	want, _ := run(scratch, edited)
	scratch.Close()
	s1 := p.NewSessionWithLog(log, false)
	got, replayed := run(s1, edited)
	pid := s1.pid()
	s1.Close()
	for i := range want {
		if !streamsEqual(want[i], got[i]) {
			t.Fatalf("invocation %d (%s) differs after splice", i, edited[i].Macro)
		}
	}
	t.Logf("edited fn invocation %d and impl invocation %d of %d; %d served from the log; session process started: %v", edit, editImpl, len(edited), replayed, pid != 0)
	if os.Getenv("PROCMACRO_VERBOSE") != "" {
		t.Logf("spliced output: %s", got[edit])
	}
}

func TestPositionDependent(t *testing.T) {
	p, lib := statefulLib(t)
	sm := base.NewSourceMap()
	f := sm.AddFile("/src/x.rs", []byte("env_info!(a)"), 0, base.Edition2021)
	cs := base.Span{Lo: f.Start, Hi: f.End()}
	in := syntax.TokenStreamAlone(syntax.NewIdentToken("a", syntax.IdentNormal, base.Span{Lo: f.Start + 10, Hi: f.Start + 11}))
	pos := keyed(ExpandRequest{Macro: "env_info", Kind: MacroBang, Input: in, CallSite: cs, DefSite: cs, MixedSite: cs, Sources: sm}, false)
	plain := keyed(ExpandRequest{Macro: "identity", Kind: MacroBang, Input: in, CallSite: cs, DefSite: cs, MixedSite: cs, Sources: sm}, false)
	s0 := p.NewSession()
	r1, err := lib.ExpandIn(s0, plain)
	if err != nil || r1.PositionDependent {
		t.Fatalf("identity: %v %v", r1.PositionDependent, err)
	}
	r2, err := lib.ExpandIn(s0, pos)
	if err != nil || !r2.PositionDependent {
		t.Fatalf("env_info: %v %v", r2.PositionDependent, err)
	}
	log := s0.Log()
	s0.Close()
	if e := log.Libs[0].Entries; e[0].PositionDependent || !e[1].PositionDependent {
		t.Fatalf("log flags %v %v", e[0].PositionDependent, e[1].PositionDependent)
	}
	// The position-dependent entry is never served.
	s1 := p.NewSessionWithLog(log, false)
	defer s1.Close()
	_, rep := expandAll(t, lib, s1, []ExpandRequest{plain, pos})
	if !rep[0] || rep[1] {
		t.Errorf("replayed %v", rep)
	}
}

func TestFindBodies(t *testing.T) {
	sm := base.NewSourceMap()
	_, in := newTestFile(t, sm, "/b.rs", "fn f() { a.b(c, [1, 2]); }")
	body := in.Get(in.Len() - 1).Group
	rt, err := RoundTrip(body.Stream)
	if err != nil {
		t.Fatal(err)
	}
	verb := syntax.NewDelimitedTree(body.DSpan, syntax.DelimSpacing{}, body.Delim, rt)
	re, err := ReemitBody(body, BodyReemitted)
	if err != nil {
		t.Fatal(err)
	}
	// out = { verbatim } ( reemitted ) x
	inner := syntax.NewTokenStream([]syntax.TokenTree{re})
	out := syntax.NewTokenStream([]syntax.TokenTree{verb,
		syntax.NewDelimitedTree(syntax.DelimSpan{}, syntax.DelimSpacing{}, syntax.Paren, inner),
		syntax.TokenAlone(syntax.NewIdentToken("x", syntax.IdentNormal, base.Span{}))})
	ms := FindBodies(out, []*syntax.Delimited{body})
	if len(ms) != 2 || ms[0].Form != BodyVerbatim || ms[1].Form != BodyReemitted || len(ms[1].Path) != 2 {
		t.Fatalf("matches %+v", ms)
	}
	_, nb := newTestFile(t, sm, "/n.rs", "{ 42 }")
	spliced, err := SpliceBodies(out, ms, []*syntax.Delimited{nb.Get(0).Group})
	if err != nil {
		t.Fatal(err)
	}
	if got := spliced.String(); got != "{ 42 } ({ 42 }) x" {
		t.Errorf("spliced %q", got)
	}
	if got := FindBodies(spliced, []*syntax.Delimited{nb.Get(0).Group}); len(got) != 2 {
		t.Errorf("re-found %d", len(got))
	}
}
