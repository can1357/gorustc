package resolve

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
)

// UnprettyExpanded runs the eager phase over sess's crate graph and
// renders the expanded root crate exactly as `rustc -Zunpretty=expanded`
// prints it. It has the shape of the driver's -Zunpretty hook.
func UnprettyExpanded(sess *session.Session) (string, error) {
	tcx := middle.New(sess)
	if _, err := RunEager(tcx); err != nil {
		return "", err
	}
	r := ForCrate(tcx, sess.Graph.Root)
	r.ForceAllBodies(tcx)
	return r.ExpandedText(), nil
}

// ExpandedText renders the crate's expanded AST as rustc's print_crate
// with is_expanded set: comments of the root file are interleaved, and
// `#![feature(prelude_import)]` (plus `#![no_std]` in 2015 crates) is faked
// up unless the crate is `#![no_core]`.
func (r *Resolver) ExpandedText() string {
	krate := r.AST
	sm := r.prog.sess.Sources
	if !hasAttr(krate.Attrs, "no_core") {
		var g syntax.AttrIdGenerator
		fake := []*syntax.Attribute{syntax.MkAttrNestedWord(&g, syntax.AttrInner, "feature", "prelude_import", base.Span{}, r.Crate.Edition)}
		if r.Crate.Edition == base.Edition2015 {
			fake = append(fake, syntax.MkAttrWord(&g, syntax.AttrInner, "no_std", base.Span{}, r.Crate.Edition))
		}
		k := *krate
		k.Attrs = append(fake, krate.Attrs...)
		krate = &k
	}
	return syntax.PrintCrate(krate, syntax.PrintCrateOptions{
		SourceMap:       sm,
		File:            sm.File(r.GraphRoot.Span.Lo),
		Edition:         r.Crate.Edition,
		DollarCrateName: r.DollarCrateName,
		ForcedBody:      r.forcedBodyOf(),
	})
}

// forcedBodyOf returns the printer hook mapping the crate's forced lazy
// bodies to their expansion (nil without lazy bodies).
func (r *Resolver) forcedBodyOf() func(*syntax.LazyBody) (*syntax.Block, *syntax.Expr) {
	if len(r.units) == 0 {
		return nil
	}
	m := make(map[*syntax.LazyBody]*BodyUnit, len(r.units))
	for _, u := range r.units {
		if u.done.Load() {
			m[u.lazy] = u
		}
	}
	return func(l *syntax.LazyBody) (*syntax.Block, *syntax.Expr) {
		if u := m[l]; u != nil {
			return u.Block, u.Expr
		}
		return nil, nil
	}
}
