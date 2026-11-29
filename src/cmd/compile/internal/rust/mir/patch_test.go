package mir

import (
	"slices"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/ty"
)

func TestMirPatch(t *testing.T) {
	b, _ := visitBody()
	nBlocks, nLocals := b.BasicBlocks.Len(), len(b.LocalDecls)
	b.BasicBlocks.Get(1).Statements = []Statement{NewNop(SourceInfo{Span: base.Span{Lo: 5, Hi: 6}})}
	p := NewMirPatch(b)
	tmp := p.NewTemp(ty.Types.U8, base.Span{})
	if tmp != Local(nLocals) || p.LocalTy(tmp) != ty.Types.U8 {
		t.Fatalf("new temp %v", tmp)
	}
	resume := p.ResumeBlock()
	if resume != BasicBlock(nBlocks) || p.ResumeBlock() != resume {
		t.Fatalf("resume block %v", resume)
	}
	term := p.TerminateBlock(TerminateInCleanup)
	if p.TerminateBlock(TerminateInCleanup) != term || p.TerminateBlock(TerminateAbi) == term {
		t.Errorf("terminate block caching")
	}
	loc := Location{Block: 1, StatementIndex: 0}
	p.AddStatement(loc, NewStorageLive(SourceInfo{}, tmp))
	p.AddAssign(loc, PlaceFromLocal(tmp), &Use{Operand: CopyOf(PlaceFromLocal(9))})
	p.AddStatement(Location{Block: 1, StatementIndex: 1}, NewStorageDead(SourceInfo{}, tmp))
	p.NopStatement(Location{Block: 0, StatementIndex: 0})
	p.MutateTerminator(b, 1, func(k TerminatorKind) { k.(*Drop).Unwind = UnwindActionCleanup(resume) })
	if !p.IsTermPatched(1) {
		t.Errorf("IsTermPatched")
	}
	p.PatchTerminator(3, &Unreachable{})
	if p.SourceInfoForLocation(b, Location{Block: resume}).Span != (base.Span{}) {
		t.Errorf("source info of new block")
	}
	origDrop := b.Block(1).Term().Kind.(*Drop)
	p.Apply(b)

	if b.BasicBlocks.Len() != nBlocks+3 || len(b.LocalDecls) != nLocals+1 {
		t.Fatalf("blocks %d locals %d", b.BasicBlocks.Len(), len(b.LocalDecls))
	}
	if b.Block(0).Statements[0].Kind != StmtNop {
		t.Errorf("nop not applied")
	}
	s := b.Block(1).Statements
	kinds := []StatementKind{s[0].Kind, s[1].Kind, s[2].Kind, s[3].Kind}
	if !slices.Equal(kinds, []StatementKind{StmtStorageLive, StmtAssign, StmtNop, StmtStorageDead}) {
		t.Errorf("statement order %v", kinds)
	}
	if s[0].SourceInfo.Span.Lo != 5 || s[3].SourceInfo.Span != (base.Span{}) {
		t.Errorf("inserted statements' source info: %v %v", s[0].SourceInfo, s[3].SourceInfo)
	}
	if d := b.Block(1).Term().Kind.(*Drop); d.Unwind.Block != resume || origDrop.Unwind.Kind != UnwindContinue {
		t.Errorf("mutated terminator: patched %v, original %v", d.Unwind, origDrop.Unwind)
	}
	if _, ok := b.Block(3).Term().Kind.(*Unreachable); !ok {
		t.Errorf("patched terminator")
	}
	if !b.Block(resume).IsCleanup || !b.Block(term).IsCleanup {
		t.Errorf("new blocks not cleanup")
	}
	if got := b.BasicBlocks.Predecessors()[resume]; !slices.Equal(got, []BasicBlock{1}) {
		t.Errorf("caches not invalidated: preds(resume) = %v", got)
	}
}

func TestMirPatchReusesExistingBlocks(t *testing.T) {
	b := cleanupBody()
	p := NewMirPatch(b)
	if p.ResumeBlock() != 6 || p.UnreachableNoCleanupBlock() != 3 || p.UnreachableCleanupBlock() != 8 {
		t.Errorf("existing blocks not reused")
	}
	asm := &InlineAsm{Template: []hir.InlineAsmTemplatePiece{{String: "nop"}}, Targets: []BasicBlock{1}, Unwind: UnwindActionUnreachable}
	p.PatchTerminator(7, asm)
	p.Apply(b)
	if b.BasicBlocks.Len() != 9 || b.Block(7).Term().Kind != TerminatorKind(asm) {
		t.Errorf("apply")
	}
}
