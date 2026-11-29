package resolve

import (
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/lower"
	"cmd/compile/internal/rust/syntax"
)

// pathSourceKind is the tag of rustc's PathSource.
type pathSourceKind uint8

const (
	psType pathSourceKind = iota
	psTypeParam
	psTrait
	psExpr
	psPat
	psStruct
	psTupleStruct
	psTraitItem
	psDelegation
	psExternItemImpl
	psPreciseCapturingArg
	psReturnTypeNotation
	psDefineOpaques
	psMacro
	psModule
)

// pathSource is rustc's PathSource without the diagnostic payloads.
type pathSource struct {
	kind pathSourceKind
	// aliasMaybe is AliasPossibility::Maybe for psTrait.
	aliasMaybe bool
	// ns is the namespace of psTraitItem and psPreciseCapturingArg.
	ns base.Namespace
}

func (s pathSource) namespace() base.Namespace {
	switch s.kind {
	case psType, psTypeParam, psTrait, psStruct, psDefineOpaques, psModule:
		return base.TypeNS
	case psTraitItem, psPreciseCapturingArg:
		return s.ns
	case psMacro:
		return base.MacroNS
	}
	return base.ValueNS
}

func (s pathSource) deferToTypeck() bool {
	switch s.kind {
	case psType, psTypeParam, psExpr, psPat, psStruct, psTupleStruct, psDelegation, psReturnTypeNotation:
		return true
	}
	return false
}

func defTagIn(r hir.Res, tags ...base.DefKind) bool {
	if r.Kind != hir.ResDef {
		return false
	}
	for _, t := range tags {
		if r.Def.Tag == t {
			return true
		}
	}
	return false
}

// isExpected is rustc's PathSource::is_expected.
func (s pathSource) isExpected(r hir.Res) bool {
	switch s.kind {
	case psDefineOpaques:
		return defTagIn(r, base.DefStruct, base.DefUnion, base.DefEnum, base.DefTyAlias, base.DefAssocTy) ||
			r.Kind == hir.ResSelfTyAlias
	case psType:
		return defTagIn(r, base.DefStruct, base.DefUnion, base.DefEnum, base.DefTrait, base.DefTraitAlias,
			base.DefTyAlias, base.DefAssocTy, base.DefTyParam, base.DefOpaqueTy, base.DefForeignTy) ||
			r.Kind == hir.ResPrimTy || r.Kind == hir.ResSelfTyParam || r.Kind == hir.ResSelfTyAlias
	case psTypeParam:
		return defTagIn(r, base.DefStruct, base.DefUnion, base.DefEnum, base.DefTrait, base.DefTraitAlias,
			base.DefTyAlias, base.DefAssocTy, base.DefTyParam, base.DefOpaqueTy, base.DefAnonConst,
			base.DefAssocConst, base.DefConst, base.DefConstParam, base.DefForeignTy) ||
			r.Kind == hir.ResPrimTy || r.Kind == hir.ResSelfTyParam || r.Kind == hir.ResSelfTyAlias
	case psTrait:
		if s.aliasMaybe {
			return defTagIn(r, base.DefTrait, base.DefTraitAlias)
		}
		return r.IsDef(base.DefTrait)
	case psExpr:
		return defTagIn(r, base.DefCtor, base.DefConst, base.DefStatic, base.DefFn, base.DefAssocFn,
			base.DefAssocConst, base.DefConstParam) || r.Kind == hir.ResLocal || r.Kind == hir.ResSelfCtor
	case psPat:
		return r.ExpectedInUnitStructPat() || defTagIn(r, base.DefConst, base.DefAssocConst)
	case psTupleStruct:
		return r.ExpectedInTupleStructPat()
	case psStruct:
		return defTagIn(r, base.DefStruct, base.DefUnion, base.DefVariant, base.DefTyAlias, base.DefAssocTy) ||
			r.Kind == hir.ResSelfTyParam || r.Kind == hir.ResSelfTyAlias
	case psTraitItem:
		if s.ns == base.ValueNS {
			return defTagIn(r, base.DefAssocConst, base.DefAssocFn)
		}
		return s.ns == base.TypeNS && r.IsDef(base.DefAssocTy)
	case psReturnTypeNotation:
		return r.IsDef(base.DefAssocFn)
	case psDelegation:
		return defTagIn(r, base.DefFn, base.DefAssocFn)
	case psExternItemImpl:
		return defTagIn(r, base.DefFn, base.DefAssocFn, base.DefCtor, base.DefStatic)
	case psPreciseCapturingArg:
		switch s.ns {
		case base.ValueNS:
			return r.IsDef(base.DefConstParam)
		case base.TypeNS:
			return r.IsDef(base.DefTyParam) || r.Kind == hir.ResSelfTyParam || r.Kind == hir.ResSelfTyAlias
		}
		return false
	case psMacro:
		return r.IsDef(base.DefMacro)
	case psModule:
		return r.IsDef(base.DefMod)
	}
	return false
}

// segments converts an AST path into resolution segments (ident and
// NodeId only) in a buffer reused between paths.
func (v *lateVisitor) segments(p *syntax.Path) []Segment {
	buf := v.segBuf[:0]
	for i := range p.Segments {
		buf = append(buf, Segment{Ident: p.Segments[i].Ident, Id: p.Segments[i].ID})
	}
	v.segBuf = buf
	return buf
}

func (v *lateVisitor) smartResolvePath(id syntax.NodeId, qself *syntax.QSelf, p *syntax.Path, src pathSource) lower.PartialRes {
	return v.smartResolvePathFragment(qself, v.segments(p), src, id, p.Span, true)
}

func pathString(path []Segment) string {
	var b strings.Builder
	for i, s := range path {
		if i > 0 {
			b.WriteString("::")
		}
		b.WriteString(s.Ident.Name)
	}
	return b.String()
}

func (v *lateVisitor) failPath(sp base.Span, path []Segment, what string) {
	panic(&base.ICE{Span: sp, Msg: "late resolution: " + what + " `" + pathString(path) + "` in " + v.tcx.DefPathDebugStr(v.owner)})
}

// smartResolvePathFragment is rustc's smart_resolve_path_fragment for valid
// programs: a resolution that rustc would report as an error is an
// internal error here.
func (v *lateVisitor) smartResolvePathFragment(qself *syntax.QSelf, path []Segment, src pathSource, id syntax.NodeId, sp base.Span, record bool) lower.PartialRes {
	ns := src.namespace()
	pr, found, failed := v.resolveQPathAnywhere(qself, path, ns, src.deferToTypeck(), id, sp, src)
	switch {
	case failed:
		v.failPath(sp, path, "failed to resolve")
	case found && pr.UnresolvedSegments == 0:
		if !src.isExpected(pr.Base.R) && pr.Base.R.Kind != hir.ResErr {
			v.failPath(sp, path, "unexpected resolution "+pr.Base.R.String()+" of")
		}
	case found && src.deferToTypeck():
		if ns == base.ValueNS {
			v.recordTraitsInScope(id, path[len(path)-1].Ident)
		}
	default:
		v.failPath(sp, path, "cannot find")
	}
	if record {
		v.record(id, pr)
	}
	return pr
}

// resolveQPathAnywhere is rustc's resolve_qpath_anywhere: the primary
// namespace first, then the others, then the macro namespace.
func (v *lateVisitor) resolveQPathAnywhere(qself *syntax.QSelf, path []Segment, primary base.Namespace, deferToTypeck bool,
	id syntax.NodeId, sp base.Span, src pathSource) (lower.PartialRes, bool, bool) {
	var fin lower.PartialRes
	haveFin := false
	for i, ns := range [3]base.Namespace{primary, base.TypeNS, base.ValueNS} {
		if i != 0 && ns == primary {
			continue
		}
		pr, ok, failed := v.resolveQPath(qself, path, ns, id, sp, src)
		if failed {
			return lower.PartialRes{}, false, true
		}
		if ok && (pr.UnresolvedSegments == 0 || deferToTypeck) {
			return pr, true, false
		}
		if ok && !haveFin {
			fin, haveFin = pr, true
		}
	}
	if qself == nil {
		res := v.r.ResolvePath(path, base.MacroNS, true, &v.ps, ResolveOpts{})
		if res.Kind == PathNonModule {
			return lower.PartialRes{Base: lower.Res{R: res.Res.BaseRes}, UnresolvedSegments: res.Res.UnresolvedSegments}, true, false
		}
	}
	return fin, haveFin, false
}

// resolveQPath is rustc's resolve_qpath: it returns the resolution (ok
// false: none) or failed for an error in a non-final segment.
func (v *lateVisitor) resolveQPath(qself *syntax.QSelf, path []Segment, ns base.Namespace, id syntax.NodeId, sp base.Span,
	src pathSource) (lower.PartialRes, bool, bool) {
	if qself != nil {
		if qself.Position == 0 {
			root := hir.DefRes(hir.Kind(base.DefMod), base.DefId{Krate: v.r.Krate, Index: 0})
			return lower.PartialRes{Base: lower.Res{R: root}, UnresolvedSegments: len(path)}, true, false
		}
		tr := v.smartResolvePathFragment(nil, path[:qself.Position], pathSource{kind: psTrait}, id, qself.PathSpan, false)
		if tr.Base.R.Kind == hir.ResErr {
			return tr, true, false
		}
		ins := base.TypeNS
		if qself.Position+1 == len(path) {
			ins = ns
		}
		pr := v.smartResolvePathFragment(nil, path[:qself.Position+1], pathSource{kind: psTraitItem, ns: ins}, id, sp, false)
		pr.UnresolvedSegments += len(path) - qself.Position - 1
		return pr, true, false
	}
	res := v.r.ResolvePathWithLexical(path, ns, true, &v.ps, v.opts, v.lexical)
	switch res.Kind {
	case PathNonModule:
		b := lower.Res{R: res.Res.BaseRes}
		if b.R.Kind == hir.ResLocal {
			b.Binding = v.lastLocal
		}
		return lower.PartialRes{Base: b, UnresolvedSegments: res.Res.UnresolvedSegments}, true, false
	case PathIndeterminate:
		base.Bugf("resolve: indeterminate path result in late resolution")
	}
	isModule := res.Kind == PathModule && res.Module.Kind == MURModule
	if isModule && !res.Module.Module.IsNormal() {
		mr, _ := res.Module.Module.Res()
		return lower.PartialRes{Base: lower.Res{R: mr}}, true, false
	}
	if (isModule || res.Kind == PathFailed) && (ns == base.TypeNS || len(path) > 1) {
		if prim, ok := hir.PrimTyFromName(path[0].Ident.Name); ok {
			pr := hir.PrimRes(prim)
			if path[0].Id != syntax.DummyNodeId {
				v.record(path[0].Id, lower.PartialRes{Base: lower.Res{R: pr}})
			}
			return lower.PartialRes{Base: lower.Res{R: pr}, UnresolvedSegments: len(path) - 1}, true, false
		}
	}
	if isModule {
		mr, _ := res.Module.Module.Res()
		return lower.PartialRes{Base: lower.Res{R: mr}}, true, false
	}
	if res.Kind == PathFailed && !res.IsErrorFromLastSegment {
		return lower.PartialRes{}, false, true
	}
	return lower.PartialRes{}, false, false
}

// recordSegment is rustc's record_segment_res: the first resolution
// recorded for a segment wins.
func (v *lateVisitor) recordSegment(id syntax.NodeId, res hir.Res) {
	b := lower.Res{R: res}
	if res.Kind == hir.ResLocal {
		b.Binding = v.lastLocal
	}
	v.recs = append(v.recs, v.makeRecord(id, lower.PartialRes{Base: b}, true))
}

// lexicalFirstSegment is the rib walk ResolvePathWithLexical uses for the
// first segment of a path.
func (v *lateVisitor) lexicalFirstSegment(ident base.Ident, ns base.Namespace) (*Decl, hir.Res, bool, bool) {
	d, rr, isRib, ok := v.resolveIdentInLexicalScope(ident, ns, true)
	if isRib {
		v.lastLocal = rr.Binding
		return nil, rr.R, true, ok
	}
	return d, hir.Res{}, false, ok
}

// maybeResolvable reports whether ident resolves in ns at this point
// (rustc's maybe_resolve_ident_in_lexical_scope(..).is_some()).
func (v *lateVisitor) maybeResolvable(ident base.Ident, ns base.Namespace) bool {
	_, _, _, ok := v.resolveIdentInLexicalScope(ident, ns, false)
	return ok
}

// resolveIdentInLexicalScope is rustc's resolve_ident_in_lexical_scope: it
// walks the ribs of ns from the innermost and returns either a rib
// resolution (local, generic parameter, Self) or a declaration of a block
// module or of the module scope. finalize selects late-resolution
// behavior for the module scope (the proc-macro derive fallback).
func (v *lateVisitor) resolveIdentInLexicalScope(ident base.Ident, ns base.Namespace, finalize bool) (*Decl, lower.Res, bool, bool) {
	orig := ident
	var general, normalized base.SyntaxCtxt
	switch {
	case ident.Name == syntax.KwSelfUpper:
		general, normalized = base.RootCtxt, base.RootCtxt
	case ns == base.TypeNS:
		general = ident.Span.Ctxt.NormalizeToMacros20()
		normalized = general
	default:
		general = ident.Span.Ctxt.NormalizeToMacroRules()
		normalized = ident.Span.Ctxt.NormalizeToMacros20()
	}
	ident.Span.Ctxt = general
	it := v.ribsFromTop(ns)
	for {
		rib, binds, abs, ok := it.next()
		if !ok {
			break
		}
		key := base.IdentKey{Name: ident.Name, Ctxt: ident.Span.Ctxt}
		if rib.kind.containsParams() {
			key.Ctxt = normalized
		}
		for j := len(binds) - 1; j >= 0; j-- {
			if binds[j].key == key {
				return nil, v.validateRes(ns, abs, rib.kind, binds[j].res), true, true
			}
		}
		switch rib.kind {
		case lrBlock:
			if rib.module != nil {
				d, _ := v.r.ResolveIdentInScopeSet(ident, ScopeSet{Kind: ScopeSetModule, Ns: ns, Module: rib.module}, &v.ps, ResolveOpts{Late: finalize})
				if d != nil {
					return d, lower.Res{}, false, true
				}
			}
		case lrModule:
			ps := v.ps
			ps.Module = rib.module
			d, _ := v.r.ResolveIdentInScopeSet(orig, ScopeSet{Kind: ScopeSetAll, Ns: ns}, &ps, ResolveOpts{Late: finalize})
			return d, lower.Res{}, false, d != nil
		case lrMacroDefinition:
			if rib.macroDef == macroDef(ident.Span.Ctxt) {
				ident.Span.RemoveMark()
			}
		}
	}
	base.Bugf("resolve: rib walk without a module rib")
	return nil, lower.Res{}, false, false
}

// validateRes is rustc's validate_res_from_ribs reduced to its result: a
// rib resolution found in the rib with absolute index idx (of kind kind)
// that crosses a rib forbidding it becomes Res::Err (rustc reports an
// error there, except where its result is only probed).
func (v *lateVisitor) validateRes(ns base.Namespace, idx int32, kind lateRibKind, res lower.Res) lower.Res {
	if kind == lrForwardGenericParamBan {
		return lower.Res{R: hir.ErrRes}
	}
	errRes := lower.Res{R: hir.ErrRes}
	r := res.R
	isLocal := r.Kind == hir.ResLocal
	isTyParam := r.IsDef(base.DefTyParam) || r.Kind == hir.ResSelfTyParam || r.Kind == hir.ResSelfTyAlias
	isConstParam := r.IsDef(base.DefConstParam)
	if !isLocal && !isTyParam && !isConstParam {
		return res
	}
	it := v.ribsFromTop(ns)
	for {
		rib, _, abs, ok := it.next()
		if !ok || abs <= idx {
			return res
		}
		switch {
		case isLocal:
			switch rib.kind {
			case lrMoveExpr:
				if idx >= rib.firstRib {
					return errRes
				}
			case lrItem, lrAssocItem, lrConstantItem, lrConstParamTy, lrInlineAsmSym:
				return errRes
			}
		case isTyParam:
			switch rib.kind {
			case lrConstParamTy:
				adt := v.features.Enabled("min_adt_const_params") || v.features.Enabled("adt_const_params")
				if !(v.features.Enabled("generic_const_parameter_types") || (adt && r.Kind == hir.ResSelfTyAlias)) {
					return errRes
				}
			case lrConstantItem:
				if rib.noGenerics && r.Kind != hir.ResSelfTyAlias {
					return errRes
				}
			case lrItem:
				return errRes
			}
		default:
			switch rib.kind {
			case lrConstParamTy:
				if !v.features.Enabled("generic_const_parameter_types") {
					return errRes
				}
			case lrConstantItem:
				if rib.noGenerics {
					return errRes
				}
			case lrItem:
				return errRes
			}
		}
	}
}
