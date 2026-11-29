package infer

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// snapshotVarData records the variables created during a probe (rustc
// SnapshotVarData): index ranges and origins.
type snapshotVarData struct {
	tyStart, intStart, floatStart, constStart uint32
	tyOrigins                                 []TypeVariableOrigin
	nInts                                     uint32
	floatSpans                                []base.Span
	constOrigins                              []ConstVariableOrigin
}

func (d *snapshotVarData) isEmpty() bool {
	return len(d.tyOrigins) == 0 && d.nInts == 0 && len(d.floatSpans) == 0 && len(d.constOrigins) == 0
}

// FudgeInferenceIfOk runs f in a probe and returns its resolved result with
// every variable created during the probe replaced by a fresh variable
// created after it (rustc fudge_inference_if_ok). It lets expectations be
// propagated through a call's return type without committing to the
// probe's unifications. Errors are returned as is.
func FudgeInferenceIfOk[T ty.Foldable[T]](infcx *InferCtxt, f func() (T, error)) (T, error) {
	if infcx.dead != nil {
		infcx.dead.check()
	}
	before := infcx.variableLengths()
	s := infcx.StartSnapshot()
	value, err := f()
	// The origins are copied into a scratch record of infcx (a fresh one if
	// a fudge is already in progress further up the stack): rolling back
	// truncates the tables, and the fresh variables created while folding
	// would overwrite the origins in place.
	vars := &infcx.fudgeVars
	if infcx.fudgeBusy {
		vars = &snapshotVarData{}
	}
	if err == nil {
		vars.tyStart = uint32(before.tys)
		vars.intStart = uint32(before.ints)
		vars.floatStart = uint32(before.floats)
		vars.constStart = uint32(before.consts)
		vars.tyOrigins = append(vars.tyOrigins[:0], infcx.tyOrigins[before.tys:]...)
		vars.nInts = uint32(infcx.ints.len() - before.ints)
		vars.floatSpans = append(vars.floatSpans[:0], infcx.floatSpan[before.floats:]...)
		vars.constOrigins = vars.constOrigins[:0]
		for i := before.consts; i < infcx.consts.len(); i++ {
			vars.constOrigins = append(vars.constOrigins, infcx.consts.values[i].value.origin)
		}
		value = ResolveVarsIfPossible(infcx, value)
	}
	infcx.RollbackTo(s)
	if err != nil {
		var zero T
		return zero, err
	}
	if vars.isEmpty() || value.Flags()&ty.HasInfer == 0 {
		return value, nil
	}
	busy := infcx.fudgeBusy
	infcx.fudgeBusy = true
	fudger := &infcx.fudger
	if busy {
		fudger = &inferenceFudger{}
	}
	fudger.infcx, fudger.vars = infcx, vars
	value = value.FoldWith(fudger)
	fudger.infcx, fudger.vars = nil, nil
	infcx.fudgeBusy = busy
	return value, nil
}

// inferenceFudger replaces variables created in a rolled-back probe by
// fresh ones (rustc InferenceFudger).
type inferenceFudger struct {
	infcx *InferCtxt
	vars  *snapshotVarData
}

func (f *inferenceFudger) FoldTy(t *ty.Ty) *ty.Ty {
	if t.Flags()&ty.HasInfer == 0 {
		return t
	}
	if t.Kind() != ty.Infer {
		return ty.SuperFoldTy(f, t)
	}
	v := t.InferTy()
	switch v.Kind {
	case ty.TyVar:
		if v.Index >= f.vars.tyStart && int(v.Index-f.vars.tyStart) < len(f.vars.tyOrigins) {
			return f.infcx.NextTyVarWithOrigin(f.vars.tyOrigins[v.Index-f.vars.tyStart])
		}
	case ty.IntVar:
		if v.Index >= f.vars.intStart && v.Index-f.vars.intStart < f.vars.nInts {
			return f.infcx.NextIntVar()
		}
	case ty.FloatVar:
		if v.Index >= f.vars.floatStart && int(v.Index-f.vars.floatStart) < len(f.vars.floatSpans) {
			return f.infcx.NextFloatVar(f.vars.floatSpans[v.Index-f.vars.floatStart])
		}
	default:
		base.Bugf("infer: unexpected fresh variable %v in fudging", t)
	}
	return t
}

func (f *inferenceFudger) FoldConst(c *ty.Const) *ty.Const {
	if c.Flags()&ty.HasInfer == 0 {
		return c
	}
	if c.Kind() != ty.ConstInfer {
		return ty.SuperFoldConst(f, c)
	}
	v := c.InferConst()
	if v.Kind != ty.ConstVar {
		base.Bugf("infer: unexpected fresh const %v in fudging", c)
	}
	if v.Index >= f.vars.constStart && int(v.Index-f.vars.constStart) < len(f.vars.constOrigins) {
		return f.infcx.NextConstVarWithOrigin(f.vars.constOrigins[v.Index-f.vars.constStart])
	}
	return c
}
