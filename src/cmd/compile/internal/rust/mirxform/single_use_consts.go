package mirxform

// Port of rustc_mir_transform/src/single_use_consts.rs. Statement
// debuginfos are not modelled (see simplify.go), so rustc's final
// drop_invalid_debuginfos has nothing to do.

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/dataflow"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
)

// passSingleUseConsts replaces locals that are assigned a constant once and
// used once by the constant, and removes never-used constant locals,
// updating var debuginfo (rustc SingleUseConsts). It cleans up the
// `if CONST` / `match CONST` temporaries of MIR building.
var passSingleUseConsts = &pass{name: "SingleUseConsts", run: singleUseConsts, policy: mirOptLevelAtLeast(1)}

// locationPair is the only constant assignment and the only use of a
// local (NoBlock blocks when absent).
type locationPair struct {
	init, use mir.Location
}

var noLocation = mir.Location{Block: mir.NoBlock}

func singleUseConsts(_ *middle.Ctxt, body *mir.Body) {
	n := len(body.LocalDecls)
	f := &singleUseConstsFinder{
		ineligible:  dataflow.NewDenseBitSet[mir.Local](n),
		locations:   make([]locationPair, n),
		inDebugInfo: dataflow.NewDenseBitSet[mir.Local](n),
	}
	for i := range f.locations {
		f.locations[i] = locationPair{noLocation, noLocation}
	}
	f.ineligible.InsertRange(0, mir.Local(body.ArgCount+1))
	mir.WalkBody(f, body)

	blocks := body.BasicBlocks.All()
	for i, locs := range f.locations {
		l := mir.Local(i)
		if f.ineligible.Contains(l) || locs.init.Block == mir.NoBlock {
			continue
		}
		init := &blocks[locs.init.Block].Statements[locs.init.StatementIndex]
		place, rv, ok := init.AsAssign()
		if !ok {
			base.Bugf("mirxform: SingleUseConsts: %v is no longer an assignment", locs.init)
		}
		if pl, ok := place.AsLocal(); !ok || pl != l {
			base.Bugf("mirxform: SingleUseConsts: %v does not assign %v", locs.init, l)
		}
		use, ok := rv.(*mir.Use)
		if !ok {
			base.Bugf("mirxform: SingleUseConsts: %v is no longer a use", locs.init)
		}
		*init = mir.NewNop(init.SourceInfo)
		r := &localReplacer{local: l, operand: use.Operand, has: true}
		if f.inDebugInfo.Contains(l) {
			for j := range body.VarDebugInfo {
				d := &body.VarDebugInfo[j]
				if d.Const == nil && d.Place.Local == l && d.Place.Projection.IsEmpty() {
					c := *r.operand.Constant()
					d.Const = &c
					d.Place = mir.Place{}
				}
			}
		}
		if locs.use.Block == mir.NoBlock {
			continue
		}
		bd := &blocks[locs.use.Block]
		if locs.use.StatementIndex < len(bd.Statements) {
			mir.WalkStatementMut(r, &bd.Statements[locs.use.StatementIndex], locs.use)
		} else {
			mir.WalkTerminatorMut(r, bd.Term(), locs.use)
		}
		if r.has {
			base.Bugf("mirxform: SingleUseConsts: operand of %v was not used at %v", l, locs.use)
		}
	}
}

// singleUseConstsFinder records the constant assignment and the use of
// each local; locals seen in any other position are ineligible.
type singleUseConstsFinder struct {
	mir.VisitorBase
	ineligible  *dataflow.DenseBitSet[mir.Local]
	locations   []locationPair
	inDebugInfo *dataflow.DenseBitSet[mir.Local]
}

func (f *singleUseConstsFinder) VisitAssign(place *mir.Place, rv mir.Rvalue, loc mir.Location) {
	if l, ok := place.AsLocal(); ok {
		if use, ok := rv.(*mir.Use); ok && use.Operand.Kind == mir.OpConstant {
			p := &f.locations[l]
			if p.init.Block != mir.NoBlock {
				f.ineligible.Insert(l)
			} else {
				p.init = loc
			}
			return
		}
	}
	mir.SuperAssign(f, place, rv, loc)
}

func (f *singleUseConstsFinder) VisitOperand(op *mir.Operand, loc mir.Location) {
	if op.IsPlace() {
		if l, ok := op.Place.AsLocal(); ok {
			p := &f.locations[l]
			if p.use.Block != mir.NoBlock {
				f.ineligible.Insert(l)
			} else {
				p.use = loc
			}
			return
		}
	}
	mir.SuperOperand(f, op, loc)
}

func (f *singleUseConstsFinder) VisitStatement(s *mir.Statement, loc mir.Location) {
	if s.Kind == mir.StmtStorageLive || s.Kind == mir.StmtStorageDead {
		return
	}
	mir.SuperStatement(f, s, loc)
}

func (f *singleUseConstsFinder) VisitVarDebugInfo(d *mir.VarDebugInfo) {
	if d.Const == nil {
		if l, ok := d.Place.AsLocal(); ok {
			f.inDebugInfo.Insert(l)
			return
		}
	}
	mir.SuperVarDebugInfo(f, d)
}

func (f *singleUseConstsFinder) VisitLocal(l mir.Local, _ mir.PlaceContext, _ mir.Location) {
	// Any other appearance makes the local ineligible.
	f.ineligible.Insert(l)
}

// localReplacer replaces the single use of local by operand.
type localReplacer struct {
	mir.MutVisitorBase
	local   mir.Local
	operand mir.Operand
	has     bool
}

func (r *localReplacer) VisitOperand(op *mir.Operand, _ mir.Location) {
	if !op.IsPlace() {
		return
	}
	if l, ok := op.Place.AsLocal(); ok && l == r.local {
		if !r.has {
			base.Bugf("mirxform: SingleUseConsts: second use of %v", r.local)
		}
		*op = r.operand
		r.has = false
	}
}
