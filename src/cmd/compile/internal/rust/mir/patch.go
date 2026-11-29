package mir

import (
	"slices"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// MirPatch queues changes to a body — new locals, blocks and statements,
// replaced terminators, statements turned into nops — and applies them at
// once (port of rustc_mir_transform's MirPatch).
type MirPatch struct {
	termPatch         map[BasicBlock]TerminatorKind
	nopStatements     []Location
	newBlocks         []BasicBlockData
	newStatements     []patchStmt
	newLocals         []LocalDecl
	resumeBlock       BasicBlock
	unreachableClean  BasicBlock
	unreachableNormal BasicBlock
	terminateBlock    BasicBlock
	terminateReason   UnwindTerminateReason
	bodySpan          base.Span
	nextLocal         int
	nextBlock         int
}

type patchStmt struct {
	loc  Location
	stmt Statement
}

// NewMirPatch returns an empty patch for b, reusing existing empty resume,
// unreachable and terminate blocks.
func NewMirPatch(b *Body) *MirPatch {
	p := &MirPatch{
		termPatch:         make(map[BasicBlock]TerminatorKind),
		resumeBlock:       NoBlock,
		unreachableClean:  NoBlock,
		unreachableNormal: NoBlock,
		terminateBlock:    NoBlock,
		bodySpan:          b.Span,
		nextLocal:         len(b.LocalDecls),
		nextBlock:         b.BasicBlocks.Len(),
	}
	for i, bd := range b.BasicBlocks.All() {
		if len(bd.Statements) != 0 {
			continue
		}
		bb := BasicBlock(i)
		switch k := bd.Term().Kind.(type) {
		case *UnwindResume:
			p.resumeBlock = bb
		case *Unreachable:
			if bd.IsCleanup {
				p.unreachableClean = bb
			} else {
				p.unreachableNormal = bb
			}
		case *UnwindTerminate:
			p.terminateBlock, p.terminateReason = bb, k.Reason
		}
	}
	return p
}

func (p *MirPatch) newTermBlock(k TerminatorKind, cleanup bool) BasicBlock {
	return p.NewBlock(BasicBlockData{Terminator: &Terminator{SourceInfo: OutermostSourceInfo(p.bodySpan), Kind: k}, IsCleanup: cleanup})
}

// ResumeBlock returns a cleanup block that resumes unwinding.
func (p *MirPatch) ResumeBlock() BasicBlock {
	if p.resumeBlock == NoBlock {
		p.resumeBlock = p.newTermBlock(&UnwindResume{}, true)
	}
	return p.resumeBlock
}

// UnreachableCleanupBlock returns an unreachable cleanup block.
func (p *MirPatch) UnreachableCleanupBlock() BasicBlock {
	if p.unreachableClean == NoBlock {
		p.unreachableClean = p.newTermBlock(&Unreachable{}, true)
	}
	return p.unreachableClean
}

// UnreachableNoCleanupBlock returns an unreachable non-cleanup block.
func (p *MirPatch) UnreachableNoCleanupBlock() BasicBlock {
	if p.unreachableNormal == NoBlock {
		p.unreachableNormal = p.newTermBlock(&Unreachable{}, false)
	}
	return p.unreachableNormal
}

// TerminateBlock returns a cleanup block that terminates with reason.
func (p *MirPatch) TerminateBlock(reason UnwindTerminateReason) BasicBlock {
	if p.terminateBlock != NoBlock && p.terminateReason == reason {
		return p.terminateBlock
	}
	p.terminateBlock = p.newTermBlock(&UnwindTerminate{Reason: reason}, true)
	p.terminateReason = reason
	return p.terminateBlock
}

// IsTermPatched reports whether bb's terminator replacement is queued.
func (p *MirPatch) IsTermPatched(bb BasicBlock) bool { _, ok := p.termPatch[bb]; return ok }

// Block returns the data of bb, from the body or the queued new blocks.
func (p *MirPatch) Block(b *Body, bb BasicBlock) *BasicBlockData {
	if int(bb) >= b.BasicBlocks.Len() {
		return &p.newBlocks[int(bb)-b.BasicBlocks.Len()]
	}
	return b.Block(bb)
}

// NewLocalWithInfo queues a new temporary with local info.
func (p *MirPatch) NewLocalWithInfo(t *ty.Ty, span base.Span, info LocalInfo) Local {
	d := NewLocalDecl(t, span)
	d.Info = info
	p.newLocals = append(p.newLocals, d)
	return Local(p.nextLocal + len(p.newLocals) - 1)
}

// NewTemp queues a new temporary.
func (p *MirPatch) NewTemp(t *ty.Ty, span base.Span) Local {
	p.newLocals = append(p.newLocals, NewLocalDecl(t, span))
	return Local(p.nextLocal + len(p.newLocals) - 1)
}

// LocalTy returns the type of a local added by the patch.
func (p *MirPatch) LocalTy(l Local) *ty.Ty {
	if int(l) < p.nextLocal || int(l) >= p.nextLocal+len(p.newLocals) {
		base.Bugf("mir: MirPatch.LocalTy of %v which is not new", l)
	}
	return p.newLocals[int(l)-p.nextLocal].Ty
}

// NewBlock queues a new block.
func (p *MirPatch) NewBlock(d BasicBlockData) BasicBlock {
	p.newBlocks = append(p.newBlocks, d)
	return BasicBlock(p.nextBlock + len(p.newBlocks) - 1)
}

// PatchTerminator queues the replacement of bb's terminator kind.
func (p *MirPatch) PatchTerminator(bb BasicBlock, k TerminatorKind) {
	if _, ok := p.termPatch[bb]; ok {
		base.Bugf("mir: terminator of %v patched twice", bb)
	}
	p.termPatch[bb] = k
}

// MutateTerminator modifies bb's queued replacement terminator, or a copy
// of its current one.
func (p *MirPatch) MutateTerminator(b *Body, bb BasicBlock, f func(TerminatorKind)) {
	k, ok := p.termPatch[bb]
	if !ok {
		k = CloneTerminatorKind(b.Block(bb).Term().Kind)
		p.termPatch[bb] = k
	}
	f(k)
}

// NopStatement queues turning the statement at loc (of the original body)
// into a nop.
func (p *MirPatch) NopStatement(loc Location) { p.nopStatements = append(p.nopStatements, loc) }

// AddStatement queues inserting s before the statement at loc; several
// statements queued at one location keep their queue order. The source
// info is taken from the statement (or terminator) currently at loc.
func (p *MirPatch) AddStatement(loc Location, s Statement) {
	p.newStatements = append(p.newStatements, patchStmt{loc, s})
}

// AddAssign queues `place = rv` at loc.
func (p *MirPatch) AddAssign(loc Location, place Place, rv Rvalue) {
	p.AddStatement(loc, Statement{Kind: StmtAssign, Place: place, Rvalue: rv})
}

// SourceInfoForLocation returns the source info at loc, looking at queued
// new blocks too.
func (p *MirPatch) SourceInfoForLocation(b *Body, loc Location) SourceInfo {
	return sourceInfoForIndex(p.Block(b, loc.Block), loc)
}

func sourceInfoForIndex(d *BasicBlockData, loc Location) SourceInfo {
	if loc.StatementIndex < len(d.Statements) {
		return d.Statements[loc.StatementIndex].SourceInfo
	}
	return d.Term().SourceInfo
}

// Apply applies the queued changes to b.
func (p *MirPatch) Apply(b *Body) {
	if p.nextBlock != b.BasicBlocks.Len() {
		base.Bugf("mir: MirPatch applied to a body whose block count changed")
	}
	var bbs []BasicBlockData
	if len(p.termPatch) == 0 && len(p.newBlocks) == 0 {
		bbs = b.BasicBlocks.All()
	} else {
		bbs = append(b.BasicBlocks.Mut(), p.newBlocks...)
		b.BasicBlocks.SetBlocks(bbs)
	}
	b.LocalDecls = append(b.LocalDecls, p.newLocals...)
	for _, loc := range p.nopStatements {
		bbs[loc.Block].Statements[loc.StatementIndex].MakeNop()
	}
	slices.SortStableFunc(p.newStatements, func(a, c patchStmt) int {
		if a.loc.Block != c.loc.Block {
			return int(a.loc.Block) - int(c.loc.Block)
		}
		return a.loc.StatementIndex - c.loc.StatementIndex
	})
	delta := 0
	lastBB := StartBlock
	for _, ns := range p.newStatements {
		loc := ns.loc
		if loc.Block != lastBB {
			delta, lastBB = 0, loc.Block
		}
		loc.StatementIndex += delta
		d := &bbs[loc.Block]
		s := ns.stmt
		s.SourceInfo = sourceInfoForIndex(d, loc)
		d.Statements = slices.Insert(d.Statements, loc.StatementIndex, s)
		delta++
	}
	for bb, k := range p.termPatch {
		d := &bbs[bb]
		if _, ok := k.(*Unreachable); ok {
			d.Statements = d.Statements[:0]
		}
		d.Term().Kind = k
	}
}
