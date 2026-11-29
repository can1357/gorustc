package mirxform

import (
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// passPostAnalysisNormalize normalizes every type, constant and generic
// argument list of the body in the post-analysis typing env, revealing
// opaque types and normalizing specializable associated items, and drops
// the OpaqueCast projections that revealing makes redundant (rustc
// PostAnalysisNormalize). It runs at the analysis-to-runtime transition.
var passPostAnalysisNormalize = &pass{name: "PostAnalysisNormalize", run: postAnalysisNormalize}

func postAnalysisNormalize(tcx *middle.Ctxt, body *mir.Body) {
	// The body is still in an analysis phase here, so the post-analysis
	// env is requested explicitly.
	env := tcx.TypingEnvPostAnalysis(body.Source.DefId())
	mir.WalkBodyMutPreservesCfg(&postAnalysisNormalizeVisitor{tcx: tcx, env: env}, body)
}

type postAnalysisNormalizeVisitor struct {
	mir.MutVisitorBase
	tcx *middle.Ctxt
	env ty.TypingEnv
}

func (v *postAnalysisNormalizeVisitor) VisitPlace(p *mir.Place, ctx mir.PlaceContext, loc mir.Location) {
	// OpaqueCast projections are only needed while opaque types exist;
	// afterwards every opaque type is replaced by its hidden type. Avoid
	// reinterning when there is none to remove.
	elems := p.Projection.Slice()
	for i, e := range elems {
		if e.Kind != mir.ProjOpaqueCast {
			continue
		}
		kept := append(make([]mir.PlaceElem, 0, len(elems)-1), elems[:i]...)
		for _, e := range elems[i+1:] {
			if e.Kind != mir.ProjOpaqueCast {
				kept = append(kept, e)
			}
		}
		p.Projection = mir.NewProjection(kept...)
		break
	}
	mir.SuperPlaceMut(v, p, ctx, loc)
}

func (v *postAnalysisNormalizeVisitor) VisitConstOperand(c *mir.ConstOperand, loc mir.Location) {
	// try_normalize: impossible-to-satisfy where clauses may be visited
	// here (rust-lang/rust#91745).
	if n, ok := v.tryNormalizeConst(c.Const); ok {
		c.Const = n
	}
	mir.SuperConstOperandMut(v, c, loc)
}

// tryNormalizeConst normalizes all parts of c, or reports failure if any
// part fails to normalize.
func (v *postAnalysisNormalizeVisitor) tryNormalizeConst(c mir.Const) (mir.Const, bool) {
	if c.Ty != nil {
		t, ok := v.tcx.TryNormalizeErasingRegions(v.env, c.Ty)
		if !ok {
			return c, false
		}
		c.Ty = t
	}
	switch c.Kind {
	case mir.ConstTy:
		tc, ok := middle.TryNormalizeErasingRegionsOf(v.tcx, v.env, c.TyConst)
		if !ok {
			return c, false
		}
		c.TyConst = tc
	case mir.ConstUnevaluated:
		args, ok := middle.TryNormalizeErasingRegionsOf(v.tcx, v.env, c.Uneval.Args)
		if !ok {
			return c, false
		}
		c.Uneval.Args = args
	}
	return c, true
}

func (v *postAnalysisNormalizeVisitor) VisitTy(t **ty.Ty, _ mir.TyContext) {
	if n, ok := v.tcx.TryNormalizeErasingRegions(v.env, *t); ok {
		*t = n
	}
}

func (v *postAnalysisNormalizeVisitor) VisitArgs(args *ty.GenericArgs, _ mir.Location) {
	if n, ok := middle.TryNormalizeErasingRegionsOf(v.tcx, v.env, *args); ok {
		*args = n
	}
}
