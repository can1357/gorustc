package mirutil

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// fb builds a body by hand in the order rustc numbers locals and blocks.
type fb struct {
	e    *testEnv
	body *mir.Body
}

// fn starts the body of fn def with argument types args and return type
// ret; parameters get debug info names from names.
func (e *testEnv) fn(def base.DefId, ret *ty.Ty, names []string, args ...*ty.Ty) *fb {
	locals := []mir.LocalDecl{mir.NewLocalDecl(ret, base.Span{})}
	for _, a := range args {
		locals = append(locals, mir.NewLocalDecl(a, base.Span{}).Immutable())
	}
	b := mir.NewBody(mir.ItemSource(def), nil, []mir.SourceScopeData{{ParentScope: mir.NoSourceScope, InlinedParentScope: mir.NoSourceScope}}, locals, len(args), nil, base.Span{}, nil)
	f := &fb{e: e, body: b}
	for i, n := range names {
		f.debug(n, mir.Local(i+1), mir.OutermostSourceScope)
	}
	return f
}

// tmp adds a `let mut` local.
func (f *fb) tmp(t *ty.Ty) mir.Local {
	f.body.LocalDecls = append(f.body.LocalDecls, mir.NewLocalDecl(t, base.Span{}))
	return mir.Local(len(f.body.LocalDecls) - 1)
}

// imm adds a `let` local.
func (f *fb) imm(t *ty.Ty) mir.Local {
	f.body.LocalDecls = append(f.body.LocalDecls, mir.NewLocalDecl(t, base.Span{}).Immutable())
	return mir.Local(len(f.body.LocalDecls) - 1)
}

// scope adds a child scope of parent.
func (f *fb) scope(parent mir.SourceScope) mir.SourceScope {
	f.body.SourceScopes = append(f.body.SourceScopes, mir.SourceScopeData{ParentScope: parent, InlinedParentScope: mir.NoSourceScope})
	return mir.SourceScope(len(f.body.SourceScopes) - 1)
}

// in moves local l into scope s.
func (f *fb) in(l mir.Local, s mir.SourceScope) { f.body.LocalDecls[l].SourceInfo.Scope = s }

func (f *fb) debug(name string, l mir.Local, s mir.SourceScope) {
	f.body.VarDebugInfo = append(f.body.VarDebugInfo, mir.VarDebugInfo{Name: name, SourceInfo: mir.SourceInfo{Scope: s}, Place: mir.PlaceFromLocal(l)})
}

// block appends a block with statements and terminator k.
func (f *fb) block(k mir.TerminatorKind, stmts ...mir.Statement) mir.BasicBlock {
	return f.body.BasicBlocks.Push(mir.BasicBlockData{Statements: stmts, Terminator: &mir.Terminator{Kind: k}})
}

// cleanup appends a cleanup block.
func (f *fb) cleanup(k mir.TerminatorKind, stmts ...mir.Statement) mir.BasicBlock {
	return f.body.BasicBlocks.Push(mir.BasicBlockData{Statements: stmts, Terminator: &mir.Terminator{Kind: k}, IsCleanup: true})
}

var si mir.SourceInfo

func live(l mir.Local) mir.Statement               { return mir.NewStorageLive(si, l) }
func dead(l mir.Local) mir.Statement               { return mir.NewStorageDead(si, l) }
func asg(p mir.Place, rv mir.Rvalue) mir.Statement { return mir.NewAssign(si, p, rv) }
func pl(l mir.Local) mir.Place                     { return mir.PlaceFromLocal(l) }
func fld(p mir.Place, i int, t *ty.Ty) mir.Place {
	return p.ProjectDeeper(mir.FieldElem(mir.FieldIdx(i), t))
}
func deref(p mir.Place) mir.Place                   { return p.Deref() }
func cp(p mir.Place) mir.Operand                    { return mir.CopyOf(p) }
func mv(p mir.Place) mir.Operand                    { return mir.MoveOf(p) }
func use(op mir.Operand) mir.Rvalue                 { return &mir.Use{Operand: op} }
func bin(op mir.BinOp, a, b mir.Operand) mir.Rvalue { return &mir.BinaryOp{Op: op, Lhs: a, Rhs: b} }
func un(op mir.UnOp, a mir.Operand) mir.Rvalue      { return &mir.UnaryOp{Op: op, Operand: a} }
func ret() mir.TerminatorKind                       { return &mir.Return{} }
func gotoB(b mir.BasicBlock) mir.TerminatorKind     { return &mir.Goto{Target: b} }

func cint(v int64, t *ty.Ty) mir.Operand {
	size := uint8(8)
	switch t {
	case ty.Types.I8, ty.Types.U8:
		size = 1
	case ty.Types.I16, ty.Types.U16:
		size = 2
	case ty.Types.I32, ty.Types.U32, ty.Types.Char, ty.Types.F32:
		size = 4
	case ty.Types.I128, ty.Types.U128:
		size = 16
	}
	return mir.ConstFromScalar(t, mir.Scalar{Int: ty.NewScalarInt(base.U128FromI64(v), size)}, base.Span{})
}

func cbool(b bool) mir.Operand {
	return mir.ConstantOf(&mir.ConstOperand{Const: mir.BoolConst(b)})
}

func cunit() mir.Operand { return mir.ZeroSizedConstant(ty.Types.Unit, base.Span{}) }

func assertK(cond mir.Operand, expected bool, msg mir.AssertKind, target mir.BasicBlock) mir.TerminatorKind {
	return &mir.Assert{Cond: cond, Expected: expected, Msg: &msg, Target: target, Unwind: mir.UnwindActionContinue}
}

func switchBool(discr mir.Operand, f, t mir.BasicBlock) mir.TerminatorKind {
	return mir.NewIf(discr, t, f)
}

func switchN(discr mir.Operand, values []int64, targets []mir.BasicBlock, otherwise mir.BasicBlock) mir.TerminatorKind {
	vs := make([]base.Uint128, len(values))
	for i, v := range values {
		vs[i] = base.U128FromI64(v)
	}
	return &mir.SwitchInt{Discr: discr, Targets: mir.NewSwitchTargets(vs, targets, otherwise)}
}

func call(fn mir.Operand, dest mir.Place, target mir.BasicBlock, unwind mir.UnwindAction, args ...mir.Operand) mir.TerminatorKind {
	c := &mir.Call{Func: fn, Destination: dest, Target: target, Unwind: unwind, CallSource: mir.CallNormal}
	for _, a := range args {
		c.Args = append(c.Args, mir.Spanned[mir.Operand]{Node: a})
	}
	return c
}
