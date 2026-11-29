package procmacro

import "cmd/compile/internal/rust/syntax"

// Helpers for splicing a body group into a cached proc-macro output
// (body-insensitive attribute macros, design C2). The caller (expand)
// decides when to splice; these encode how a group comes back from a proc
// macro.

// BodyForm is how a macro's output carries a group of its input.
type BodyForm uint8

const (
	// BodyVerbatim: the group was passed through as a token tree; it comes
	// back as [RoundTrip] makes it, delimiter spans unchanged.
	BodyVerbatim BodyForm = iota
	// BodyReemitted: the macro parsed the group and printed it back, as
	// syn does; every group in it (the outer one included) was re-created
	// with Group::set_span, so both delimiter spans are the group's entire
	// span. Tokens keep their spans.
	BodyReemitted
)

// MatchBody reports whether out is body as a proc macro returns it, and in
// which form. Both forms require the tokens to be exactly those of
// RoundTrip(body) with their spans.
func MatchBody(out, body *syntax.Delimited) (BodyForm, bool) {
	rt, err := RoundTrip(body.Stream)
	if err != nil || out.Delim.Kind != body.Delim.Kind {
		return 0, false
	}
	for _, f := range [...]BodyForm{BodyVerbatim, BodyReemitted} {
		if out.DSpan == bodyDSpan(body.DSpan, f) && sameForm(out.Stream, rt, f) {
			return f, true
		}
	}
	return 0, false
}

func bodyDSpan(ds syntax.DelimSpan, f BodyForm) syntax.DelimSpan {
	if f == BodyReemitted {
		return syntax.DelimSpanFromSingle(ds.Entire())
	}
	return ds
}

// sameForm compares out with the round-tripped rt, transforming rt's
// group spans per f.
func sameForm(out, rt syntax.TokenStream, f BodyForm) bool {
	x, y := out.Trees(), rt.Trees()
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		p, q := &x[i], &y[i]
		if (p.Group == nil) != (q.Group == nil) {
			return false
		}
		if p.Group == nil {
			if !streamsEqual(out.Slice(i, i+1), rt.Slice(i, i+1)) {
				return false
			}
			continue
		}
		g, h := p.Group, q.Group
		if g.Delim != h.Delim || g.Spacing != h.Spacing || g.DSpan != bodyDSpan(h.DSpan, f) || !sameForm(g.Stream, h.Stream, f) {
			return false
		}
	}
	return true
}

// ReemitBody returns body as a macro returning it in form f produces it,
// for splicing into a cached output whose old body matched in form f.
func ReemitBody(body *syntax.Delimited, f BodyForm) (syntax.TokenTree, error) {
	rt, err := RoundTrip(body.Stream)
	if err != nil {
		return syntax.TokenTree{}, err
	}
	delim := body.Delim
	if delim.Kind == syntax.DelimInvisible {
		delim.Origin = syntax.InvisibleOrigin{ProcMacro: true}
	}
	return syntax.NewDelimitedTree(bodyDSpan(body.DSpan, f), syntax.DelimSpacing{}, delim, reform(rt, f)), nil
}

func reform(s syntax.TokenStream, f BodyForm) syntax.TokenStream {
	if f == BodyVerbatim {
		return s
	}
	trees := append([]syntax.TokenTree(nil), s.Trees()...)
	for i := range trees {
		if g := trees[i].Group; g != nil {
			trees[i] = syntax.NewDelimitedTree(bodyDSpan(g.DSpan, f), g.Spacing, g.Delim, reform(g.Stream, f))
		}
	}
	return syntax.NewTokenStream(trees)
}

// BodyMatch is one occurrence of an input body group in a macro's output.
type BodyMatch struct {
	// Body indexes the bodies passed to FindBodies.
	Body int
	// Form is how the group was returned.
	Form BodyForm
	// Path locates the group: tree indices from the output's top level
	// down to the group itself.
	Path []int
}

// FindBodies locates every occurrence in out of the given input body
// groups (e.g. the body of a `fn` item, or the method bodies of an `impl`
// block), each in a uniform form ([MatchBody]). A body may occur several
// times or not at all; occurrences are reported in output order. Groups
// nested inside a matched occurrence are not searched further.
//
// A caller masking bodies out of a cache key must mask exactly the bodies
// found in the live output, and serve a cached output with [SpliceBodies]
// using FindBodies on that cached output and its own input's bodies.
func FindBodies(out syntax.TokenStream, bodies []*syntax.Delimited) []BodyMatch {
	type cand struct {
		body int
		rt   syntax.TokenStream
	}
	// Candidate delimiter spans: a body's own and its re-emitted one.
	byDSpan := map[syntax.DelimSpan][]int{}
	rts := make([]syntax.TokenStream, len(bodies))
	ok := make([]bool, len(bodies))
	for i, b := range bodies {
		rt, err := RoundTrip(b.Stream)
		if err != nil {
			continue
		}
		rts[i], ok[i] = rt, true
		byDSpan[bodyDSpan(b.DSpan, BodyVerbatim)] = append(byDSpan[bodyDSpan(b.DSpan, BodyVerbatim)], i)
		if r := bodyDSpan(b.DSpan, BodyReemitted); r != b.DSpan {
			byDSpan[r] = append(byDSpan[r], i)
		}
	}
	var matches []BodyMatch
	var path []int
	var walk func(s syntax.TokenStream)
	walk = func(s syntax.TokenStream) {
		for i := range s.Trees() {
			g := s.Get(i).Group
			if g == nil {
				continue
			}
			path = append(path, i)
			found := false
			for _, bi := range byDSpan[g.DSpan] {
				if !ok[bi] || g.Delim.Kind != bodies[bi].Delim.Kind {
					continue
				}
				for _, f := range [...]BodyForm{BodyVerbatim, BodyReemitted} {
					if g.DSpan == bodyDSpan(bodies[bi].DSpan, f) && sameForm(g.Stream, rts[bi], f) {
						matches = append(matches, BodyMatch{Body: bi, Form: f, Path: append([]int(nil), path...)})
						found = true
						break
					}
				}
				if found {
					break
				}
			}
			if !found {
				walk(g.Stream)
			}
			path = path[:len(path)-1]
		}
	}
	walk(out)
	return matches
}

// SpliceBodies returns cachedOut with each matched occurrence (found by
// FindBodies on cachedOut) replaced by the corresponding body of bodies,
// re-emitted in the occurrence's form ([ReemitBody]); the replaced
// group keeps its spacing.
func SpliceBodies(cachedOut syntax.TokenStream, matches []BodyMatch, bodies []*syntax.Delimited) (syntax.TokenStream, error) {
	out := cachedOut
	for _, m := range matches {
		if m.Body < 0 || m.Body >= len(bodies) || len(m.Path) == 0 {
			continue
		}
		nt, err := ReemitBody(bodies[m.Body], m.Form)
		if err != nil {
			return syntax.TokenStream{}, err
		}
		out = replaceAt(out, m.Path, nt)
	}
	return out, nil
}

// replaceAt returns s with the tree at path replaced by nt (keeping the
// old tree's spacing), copying only the groups on the path.
func replaceAt(s syntax.TokenStream, path []int, nt syntax.TokenTree) syntax.TokenStream {
	trees := append([]syntax.TokenTree(nil), s.Trees()...)
	i := path[0]
	old := trees[i]
	if len(path) == 1 {
		if old.Group != nil && nt.Group != nil {
			nt.Group.Spacing = old.Group.Spacing
		}
		trees[i] = nt
	} else {
		g := old.Group
		trees[i] = syntax.NewDelimitedTree(g.DSpan, g.Spacing, g.Delim, replaceAt(g.Stream, path[1:], nt))
	}
	return syntax.NewTokenStream(trees)
}
