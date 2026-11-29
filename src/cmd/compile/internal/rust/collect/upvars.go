package collect

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
)

// The upvars_mentioned provider: a port of rustc_passes/src/upvars.rs.

func init() { providers = append(providers, provideUpvars) }

func provideUpvars() { middle.UpvarsMentionedQuery.Provide(upvarsMentioned) }

// upvarsMentioned returns the variables of enclosing bodies that closure
// def mentions, in first-mention order, nil if none. A nested closure's
// upvars count as mentions at the nested closure expression: in
// `|b| || (a, b)` the outer closure mentions `a` too, so that it can hand
// it to the inner one.
func upvarsMentioned(tcx *middle.Ctxt, def base.DefId) *middle.UpvarMap {
	if !tcx.IsClosureLike(def) {
		return nil
	}
	body := tcx.HirMaybeBodyOwnedBy(def)
	if body == nil {
		return nil
	}
	lc := &localCollector{locals: map[hir.HirId]struct{}{}}
	lc.Self = lc
	lc.VisitBody(body)

	cc := &captureCollector{tcx: tcx, locals: lc.locals, seen: map[hir.HirId]struct{}{}}
	cc.Self = cc
	cc.VisitBody(body)
	if len(cc.vars) == 0 {
		return nil
	}
	return middle.NewUpvarMap(cc.vars, cc.upvars)
}

// localCollector collects the bindings declared in a body (nested bodies
// are not visited).
type localCollector struct {
	hir.VisitorBase
	locals map[hir.HirId]struct{}
}

// VisitPat records binding patterns.
func (c *localCollector) VisitPat(p *hir.Pat) {
	if b, ok := p.Kind.(*hir.PatBinding); ok {
		c.locals[b.VarHirId] = struct{}{}
	}
	hir.WalkPat(c, p)
}

// captureCollector collects uses of locals not declared in the body.
type captureCollector struct {
	hir.VisitorBase
	tcx    *middle.Ctxt
	locals map[hir.HirId]struct{}
	seen   map[hir.HirId]struct{}
	vars   []hir.HirId
	upvars []hir.Upvar
}

func (c *captureCollector) visitLocalUse(v hir.HirId, sp base.Span) {
	if _, local := c.locals[v]; local {
		return
	}
	if _, dup := c.seen[v]; dup {
		return
	}
	c.seen[v] = struct{}{}
	c.vars = append(c.vars, v)
	c.upvars = append(c.upvars, hir.Upvar{Span: sp})
}

// VisitPath records uses of locals.
func (c *captureCollector) VisitPath(p *hir.Path, id hir.HirId) {
	if p.Res.Kind == hir.ResLocal {
		c.visitLocalUse(p.Res.LocalHirId(), p.Span)
	}
	hir.WalkPath(c, p)
}

// VisitExpr treats the upvars of a nested closure as uses at the closure
// expression.
func (c *captureCollector) VisitExpr(e *hir.Expr) {
	if cl, ok := e.Kind.(*hir.Closure); ok {
		if m := c.tcx.UpvarsMentioned(cl.DefId); m != nil {
			for i, v := range m.Vars {
				c.visitLocalUse(v, m.Upvars[i].Span)
			}
		}
	}
	hir.WalkExpr(c, e)
}
