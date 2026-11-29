package mirxform

// Port of rustc_mir_transform/src/sroa.rs.

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/dataflow"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// passScalarReplacementOfAggregates splits locals of tuple, struct and
// closure type that are only accessed through their fields into one local
// per field, until no local can be split further (rustc
// ScalarReplacementOfAggregates).
var passScalarReplacementOfAggregates = &pass{name: "ScalarReplacementOfAggregates", run: scalarReplacementOfAggregates, policy: mirOptLevelAtLeast(2)}

func scalarReplacementOfAggregates(tcx *middle.Ctxt, body *mir.Body) {
	// Coroutine layouts need optimized MIR: avoid query cycles.
	if tcx.TypeOf(body.Source.DefId()).IsCoroutine() {
		return
	}
	excluded := dataflow.ExcludedLocals(body)
	env := bodyTypingEnv(tcx, body)
	for {
		escaping := sroaEscapingLocals(tcx, excluded, body)
		repl := computeFlattening(tcx, env, body, escaping)
		dead := replaceFlattenedLocals(tcx, body, repl)
		if dead.IsEmpty() {
			return
		}
		excluded.Union(dead)
	}
}

// sroaEscapingLocals returns the locals that cannot be split: the return
// place and arguments, unions, enums, maybe-dangling types, ADTs whose
// fields cannot be projected, and locals used other than through a field
// projection, an aggregate or use assignment, or a storage marker.
func sroaEscapingLocals(tcx *middle.Ctxt, excluded *dataflow.GrowableBitSet[mir.Local], body *mir.Body) *dataflow.DenseBitSet[mir.Local] {
	isExcludedTy := func(t *ty.Ty) bool {
		switch t.Kind() {
		case ty.Adt:
			adt := t.AdtDef()
			if adt.IsUnion() || adt.IsEnum() || adt.IsMaybeDangling() || adt.IsManuallyDrop() {
				return true
			}
			// rustc AdtDef::can_project_fields.
			return adt.Repr.Simd() || adt.Repr.Flags&ty.ReprScalable != 0 || tcx.IsLangItem(adt.Did, middle.LangItemDynMetadata)
		case ty.Coroutine:
			// rustc Ty::is_like_maybe_dangling.
			return true
		}
		return false
	}
	set := dataflow.NewDenseBitSet[mir.Local](len(body.LocalDecls))
	set.InsertRange(0, mir.Local(body.ArgCount+1))
	for i := range body.LocalDecls {
		if l := mir.Local(i); excluded.Contains(l) || isExcludedTy(body.LocalDecls[i].Ty) {
			set.Insert(l)
		}
	}
	mir.WalkBody(&sroaEscapeVisitor{set: set}, body)
	return set
}

type sroaEscapeVisitor struct {
	mir.VisitorBase
	set *dataflow.DenseBitSet[mir.Local]
}

func (v *sroaEscapeVisitor) VisitLocal(l mir.Local, _ mir.PlaceContext, _ mir.Location) {
	v.set.Insert(l)
}

func (v *sroaEscapeVisitor) VisitPlace(p *mir.Place, ctx mir.PlaceContext, loc mir.Location) {
	// Mirrors replacementMap.replacePlace.
	if elems := p.Projection.Slice(); len(elems) > 0 && elems[0].Kind == mir.ProjField {
		return
	}
	mir.SuperPlace(v, p, ctx, loc)
}

func (v *sroaEscapeVisitor) VisitAssign(p *mir.Place, rv mir.Rvalue, loc mir.Location) {
	if _, ok := p.AsLocal(); ok {
		switch rv.(type) {
		case *mir.Aggregate, *mir.Use:
			// Expanded by the replacement.
			v.VisitRvalue(rv, loc)
			return
		}
	}
	mir.SuperAssign(v, p, rv, loc)
}

func (v *sroaEscapeVisitor) VisitStatement(s *mir.Statement, loc mir.Location) {
	if s.Kind == mir.StmtStorageLive || s.Kind == mir.StmtStorageDead {
		return
	}
	mir.SuperStatement(v, s, loc)
}

// Debuginfo is expanded with fragments.
func (v *sroaEscapeVisitor) VisitVarDebugInfo(*mir.VarDebugInfo) {}

// sroaFragment is the new local of one field (ok is false for fields that
// get none).
type sroaFragment struct {
	ty    *ty.Ty
	local mir.Local
	ok    bool
}

// sroaReplacementMap gives the new locals of the fields of each split
// local, indexed by field (rustc ReplacementMap).
type sroaReplacementMap struct {
	fragments [][]sroaFragment
}

// replacePlace returns the new place of `local.f.rest` if local.f was
// split out.
func (m *sroaReplacementMap) replacePlace(p mir.Place) (mir.Place, bool) {
	elems := p.Projection.Slice()
	if len(elems) == 0 || elems[0].Kind != mir.ProjField {
		return mir.Place{}, false
	}
	fields := m.fragments[p.Local]
	f := int(elems[0].Field())
	if f >= len(fields) || !fields[f].ok {
		return mir.Place{}, false
	}
	return mir.NewPlace(fields[f].local, elems[1:]...), true
}

// placeFragments returns the fragments of p if it is a split local.
func (m *sroaReplacementMap) placeFragments(p mir.Place) ([]sroaFragment, bool) {
	l, ok := p.AsLocal()
	if !ok {
		return nil, false
	}
	f := m.fragments[l]
	return f, f != nil
}

// computeFlattening gives a new local to every field of every local that
// does not escape (rustc compute_flattening).
func computeFlattening(tcx *middle.Ctxt, env ty.TypingEnv, body *mir.Body, escaping *dataflow.DenseBitSet[mir.Local]) *sroaReplacementMap {
	n := len(body.LocalDecls)
	m := &sroaReplacementMap{fragments: make([][]sroaFragment, n)}
	for i := range n {
		l := mir.Local(i)
		if escaping.Contains(l) {
			continue
		}
		decl := body.LocalDecls[l]
		dataflow.IterFields(tcx, env, decl.Ty, func(_ mir.VariantIdx, hasVariant bool, field mir.FieldIdx, fieldTy *ty.Ty) {
			// Downcasts are not supported.
			if hasVariant {
				return
			}
			nd := decl
			nd.Ty = fieldTy
			body.LocalDecls = append(body.LocalDecls, nd)
			nl := mir.Local(len(body.LocalDecls) - 1)
			fs := m.fragments[l]
			for len(fs) <= int(field) {
				fs = append(fs, sroaFragment{})
			}
			fs[field] = sroaFragment{ty: fieldTy, local: nl, ok: true}
			m.fragments[l] = fs
		})
	}
	return m
}

// replaceFlattenedLocals rewrites body with the replacements and returns
// the split locals (rustc replace_flattened_locals).
func replaceFlattenedLocals(tcx *middle.Ctxt, body *mir.Body, m *sroaReplacementMap) *dataflow.GrowableBitSet[mir.Local] {
	dead := dataflow.NewGrowableBitSet[mir.Local](0)
	for i := len(m.fragments) - 1; i >= 0; i-- {
		if m.fragments[i] != nil {
			dead.Insert(mir.Local(i))
		}
	}
	if dead.IsEmpty() {
		return dead
	}
	v := &sroaReplacementVisitor{tcx: tcx, decls: body.LocalDecls, repl: m, dead: dead, patch: mir.NewMirPatch(body)}
	for bb := range body.BasicBlocks.All() {
		mir.WalkBasicBlockMut(v, body, mir.BasicBlock(bb))
	}
	body.VarDebugInfo = v.expandVarDebugInfo(body.VarDebugInfo)
	v.patch.Apply(body)
	return dead
}

// sroaReplacementVisitor performs the replacement (rustc
// ReplacementVisitor).
type sroaReplacementVisitor struct {
	mir.MutVisitorBase
	tcx   *middle.Ctxt
	decls []mir.LocalDecl
	repl  *sroaReplacementMap
	dead  *dataflow.GrowableBitSet[mir.Local]
	patch *mir.MirPatch
}

// expandVarDebugInfo points debuginfo of split fields to their locals and
// splits debuginfo of split locals into one composite fragment per field.
func (v *sroaReplacementVisitor) expandVarDebugInfo(infos []mir.VarDebugInfo) []mir.VarDebugInfo {
	var out []mir.VarDebugInfo
	for i := range infos {
		d := infos[i]
		if d.Const != nil {
			out = append(out, d)
			continue
		}
		if p, ok := v.repl.replacePlace(d.Place); ok {
			d.Place = p
			out = append(out, d)
			continue
		}
		parts, ok := v.repl.placeFragments(d.Place)
		if !ok {
			out = append(out, d)
			continue
		}
		t := mirutil.PlaceTyOf(v.tcx, v.decls, d.Place).Ty
		for f, part := range parts {
			if !part.ok {
				continue
			}
			nd := d
			c := mir.VarDebugInfoFragment{Ty: t}
			if d.Composite != nil {
				c = mir.VarDebugInfoFragment{Ty: d.Composite.Ty, Projection: append([]mir.PlaceElem(nil), d.Composite.Projection...)}
			}
			c.Projection = append(c.Projection, mir.FieldElem(mir.FieldIdx(f), part.ty))
			nd.Composite = &c
			nd.Place = mir.PlaceFromLocal(part.local)
			out = append(out, nd)
		}
	}
	return out
}

func (v *sroaReplacementVisitor) VisitPlace(p *mir.Place, ctx mir.PlaceContext, loc mir.Location) {
	if r, ok := v.repl.replacePlace(*p); ok {
		*p = r
		return
	}
	mir.SuperPlaceMut(v, p, ctx, loc)
}

func (v *sroaReplacementVisitor) VisitLocal(l *mir.Local, _ mir.PlaceContext, _ mir.Location) {
	if v.dead.Contains(*l) {
		base.Bugf("mirxform: ScalarReplacementOfAggregates left a use of split local %v", *l)
	}
}

func (v *sroaReplacementVisitor) VisitStatement(s *mir.Statement, loc mir.Location) {
	switch s.Kind {
	case mir.StmtStorageLive, mir.StmtStorageDead:
		// Storage markers apply to all fields.
		if parts, ok := v.repl.placeFragments(mir.PlaceFromLocal(s.Local)); ok {
			for _, part := range parts {
				if part.ok {
					v.patch.AddStatement(loc, mir.Statement{Kind: s.Kind, Local: part.local})
				}
			}
			s.MakeNop()
		}
		return
	case mir.StmtAssign:
		switch rv := s.Rvalue.(type) {
		case *mir.Aggregate:
			// `a = Struct { 0: x, 1: y }` becomes `a_0 = x; a_1 = y`.
			if l, ok := s.Place.AsLocal(); ok && v.repl.fragments[l] != nil {
				parts := v.repl.fragments[l]
				for i, op := range rv.Operands {
					if i >= len(parts) {
						break
					}
					if part := parts[i]; part.ok {
						// Replace mentions of split locals in the operand.
						v.VisitOperand(&op, loc)
						v.patch.AddAssign(loc, mir.PlaceFromLocal(part.local), &mir.Use{Operand: op})
					}
				}
				s.MakeNop()
				return
			}
		case *mir.Use:
			switch rv.Operand.Kind {
			case mir.OpConstant:
				// `a = CONST` gets `a_0 = move a.0; ...` after it, for
				// constant propagation to pick up; a itself stays.
				if parts, ok := v.repl.placeFragments(s.Place); ok {
					after := loc.Successor()
					for f, part := range parts {
						if part.ok {
							rp := s.Place.ProjectDeeper(mir.FieldElem(mir.FieldIdx(f), part.ty))
							v.patch.AddAssign(after, mir.PlaceFromLocal(part.local), &mir.Use{Operand: mir.MoveOf(rp), NoRetag: rv.NoRetag})
						}
					}
					return
				}
			case mir.OpCopy, mir.OpMove:
				// `a = move? p` becomes `a_0 = move? p.0; ...`.
				if parts, ok := v.repl.placeFragments(s.Place); ok {
					for f, part := range parts {
						if !part.ok {
							continue
						}
						rp := rv.Operand.Place.ProjectDeeper(mir.FieldElem(mir.FieldIdx(f), part.ty))
						if r, ok := v.repl.replacePlace(rp); ok {
							rp = r
						}
						v.patch.AddAssign(loc, mir.PlaceFromLocal(part.local), &mir.Use{Operand: mir.Operand{Kind: rv.Operand.Kind, Place: rp}, NoRetag: rv.NoRetag})
					}
					s.MakeNop()
					return
				}
			default:
				if _, ok := v.repl.placeFragments(s.Place); ok {
					base.Bugf("mirxform: ScalarReplacementOfAggregates: runtime-checks operand assigned to a split local")
				}
			}
		}
	}
	mir.SuperStatementMut(v, s, loc)
}
