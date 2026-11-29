package mirutil

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// FoldBody returns a copy of b with every type, type-system constant and
// generic argument list folded by f (rustc's TypeFoldable for Body):
// local, projection, rvalue, constant and aggregate types and args,
// unevaluated constant args, inlined-callee instances, mentioned items,
// coroutine types and layout, and the coroutine drop shims.
func FoldBody(b *mir.Body, f ty.TypeFolder) *mir.Body {
	c := b.Clone()
	mir.WalkBodyMutPreservesCfg(&bodyFolder{f: f}, c)
	for i := range c.MentionedItems {
		m := &c.MentionedItems[i].Node
		m.Ty = m.Ty.FoldWith(f)
		if m.Target != nil {
			m.Target = m.Target.FoldWith(f)
		}
	}
	if co := c.Coroutine; co != nil {
		if l := co.CoroutineLayout; l != nil {
			for i := range l.FieldTys {
				l.FieldTys[i].Ty = l.FieldTys[i].Ty.FoldWith(f)
			}
		}
		if co.CoroutineDrop != nil {
			co.CoroutineDrop = FoldBody(co.CoroutineDrop, f)
		}
		if co.CoroutineDropAsync != nil {
			co.CoroutineDropAsync = FoldBody(co.CoroutineDropAsync, f)
		}
		if co.CoroutineDropProxyAsync != nil {
			co.CoroutineDropProxyAsync = FoldBody(co.CoroutineDropProxyAsync, f)
		}
	}
	c.IsPolymorphic = c.HasParam()
	return c
}

type bodyFolder struct {
	mir.MutVisitorBase
	f ty.TypeFolder
}

func (v *bodyFolder) VisitTy(t **ty.Ty, _ mir.TyContext)          { *t = (*t).FoldWith(v.f) }
func (v *bodyFolder) VisitTyConst(c **ty.Const, _ mir.Location)   { *c = (*c).FoldWith(v.f) }
func (v *bodyFolder) VisitArgs(a *ty.GenericArgs, _ mir.Location) { *a = a.FoldWith(v.f) }

func (v *bodyFolder) VisitConstOperand(c *mir.ConstOperand, loc mir.Location) {
	mir.SuperConstOperandMut(v, c, loc)
	if c.Const.Kind == mir.ConstTy {
		c.Const.Ty = c.Const.Ty.FoldWith(v.f)
	}
	if c.Const.Kind == mir.ConstUnevaluated {
		c.Const.Uneval.Args = c.Const.Uneval.Args.FoldWith(v.f)
	}
}

// normalizingFolder instantiates with args (if any) then normalizes in
// env, erasing regions (rustc instantiate_and_normalize_erasing_regions).
type normalizingFolder struct {
	tcx         *middle.Ctxt
	env         ty.TypingEnv
	args        ty.GenericArgs
	instantiate bool
}

func (n *normalizingFolder) FoldTy(t *ty.Ty) *ty.Ty {
	if n.instantiate {
		t = ty.Instantiate(t, n.args)
	}
	return n.tcx.NormalizeErasingRegions(n.env, t)
}

func (n *normalizingFolder) FoldConst(c *ty.Const) *ty.Const {
	if n.instantiate {
		c = ty.Instantiate(c, n.args)
	}
	return n.tcx.NormalizeConstErasingRegions(n.env, c)
}

// InstantiateMirAndNormalize instantiates body b of instance i with i's
// args (when the instance kind has a polymorphic body) and normalizes it
// in env (rustc Instance::instantiate_mir_and_normalize_erasing_regions
// applied to a whole body).
func InstantiateMirAndNormalize(tcx *middle.Ctxt, i ty.Instance, env ty.TypingEnv, b *mir.Body) *mir.Body {
	return FoldBody(b, &normalizingFolder{tcx: tcx, env: env, args: i.Args, instantiate: i.Def.HasPolymorphicMirBody()})
}

// Monomorphize instantiates t with i's args (when the instance kind has a
// polymorphic body) and normalizes it in env, for codegen of a type read
// from i's MIR (rustc instantiate_mir_and_normalize_erasing_regions).
func Monomorphize(tcx *middle.Ctxt, i ty.Instance, env ty.TypingEnv, t *ty.Ty) *ty.Ty {
	if i.Def.HasPolymorphicMirBody() {
		t = ty.Instantiate(t, i.Args)
	}
	return tcx.NormalizeErasingRegions(env, t)
}

// MonomorphizeConst is Monomorphize for a type-system constant.
func MonomorphizeConst(tcx *middle.Ctxt, i ty.Instance, env ty.TypingEnv, c *ty.Const) *ty.Const {
	if i.Def.HasPolymorphicMirBody() {
		c = ty.Instantiate(c, i.Args)
	}
	return tcx.NormalizeConstErasingRegions(env, c)
}

// MonomorphizeMirConst instantiates and normalizes the types and args of
// a MIR constant.
func MonomorphizeMirConst(tcx *middle.Ctxt, i ty.Instance, env ty.TypingEnv, c mir.Const) mir.Const {
	f := &normalizingFolder{tcx: tcx, env: env, args: i.Args, instantiate: i.Def.HasPolymorphicMirBody()}
	c.Ty = f.FoldTy(c.Ty)
	switch c.Kind {
	case mir.ConstTy:
		c.TyConst = f.FoldConst(c.TyConst)
	case mir.ConstUnevaluated:
		c.Uneval.Args = c.Uneval.Args.FoldWith(f)
	}
	return c
}

// InstantiateMir instantiates b with args without normalizing (rustc
// EarlyBinder::instantiate on a body).
func InstantiateMir(b *mir.Body, args ty.GenericArgs) *mir.Body {
	return FoldBody(b, argsFolder{args})
}

type argsFolder struct{ args ty.GenericArgs }

func (a argsFolder) FoldTy(t *ty.Ty) *ty.Ty          { return ty.Instantiate(t, a.args) }
func (a argsFolder) FoldConst(c *ty.Const) *ty.Const { return ty.Instantiate(c, a.args) }

// LocalDeclsTy returns the type of local l of b, monomorphized for i.
func LocalDeclsTy(tcx *middle.Ctxt, i ty.Instance, env ty.TypingEnv, b *mir.Body, l mir.Local) *ty.Ty {
	if int(l) >= len(b.LocalDecls) {
		base.Bugf("mirutil: local %v out of range", l)
	}
	return Monomorphize(tcx, i, env, b.LocalDecls[l].Ty)
}
