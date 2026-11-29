package typeck

import (
	"fmt"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// DumpResults renders the type-check results of the typeck root of def as
// deterministic text for golden tests: every table in ItemLocalId order,
// one line per entry, nodes identified by kind, line:col and source
// snippet. Types are printed with rustc's user-facing printer.
func DumpResults(tcx *middle.Ctxt, def base.DefId) string {
	r := tcx.Typeck(def)
	d := dumper{tcx: tcx, r: r}
	d.printf("typeck %s\n", tcx.DefPathStr(tcx.TypeckRoot(def)))
	r.NodeTypes().Items(func(id hir.ItemLocalId, t *ty.Ty) bool {
		hid := hir.HirId{Owner: r.HirOwner, Local: id}
		d.printf("  %s: %s", d.node(hid), d.ty(t))
		if args, ok := r.NodeArgsOpt(hid); ok {
			d.printf(" args=%s", d.args(args))
		}
		if td, ok := r.TypeDependentDef(hid); ok {
			d.printf(" res=%v(%s)", td.Kind.Tag, tcx.DefPathStr(td.DefId))
		}
		if fi, ok := r.OptFieldIndex(hid); ok {
			d.printf(" field=%d", fi)
		}
		if bm, ok := r.PatBindingModes().Get(hid); ok {
			d.printf(" mode=%q", strings.TrimSpace(bm.PrefixStr()))
		}
		d.printf("\n")
		if adj, ok := r.Adjustments().Get(hid); ok {
			for _, a := range adj {
				d.printf("      adj %v -> %s\n", a.Kind, d.ty(a.Target))
			}
		}
		if pa, ok := r.PatAdjustments().Get(hid); ok {
			for _, a := range pa {
				d.printf("      patadj %v from %s\n", a.Kind, d.ty(a.Source))
			}
		}
		return true
	})
	// Entries of tables keyed by nodes without a type.
	r.FieldIndices().Items(func(id hir.ItemLocalId, fi int) bool {
		hid := hir.HirId{Owner: r.HirOwner, Local: id}
		if r.NodeTypeOpt(hid) == nil {
			d.printf("  %s: field=%d\n", d.node(hid), fi)
		}
		return true
	})
	r.SkippedRefPats().Items(func(id hir.ItemLocalId) bool {
		d.printf("  skipped-ref-pat %s\n", d.node(hir.HirId{Owner: r.HirOwner, Local: id}))
		return true
	})
	r.LiberatedFnSigs().Items(func(id hir.ItemLocalId, s *ty.FnSig) bool {
		d.printf("  sig %s: %s\n", d.node(hir.HirId{Owner: r.HirOwner, Local: id}), ty.PrintFnSig(tcx, s))
		return true
	})
	r.FruFieldTypes().Items(func(id hir.ItemLocalId, ts []*ty.Ty) bool {
		var parts []string
		for _, t := range ts {
			parts = append(parts, d.ty(t))
		}
		d.printf("  fru %s: [%s]\n", d.node(hir.HirId{Owner: r.HirOwner, Local: id}), strings.Join(parts, ", "))
		return true
	})
	r.CoercionCasts().Items(func(id hir.ItemLocalId) bool {
		d.printf("  coercion-cast %s\n", d.node(hir.HirId{Owner: r.HirOwner, Local: id}))
		return true
	})
	r.SplattedDefs().Items(func(id hir.ItemLocalId, s ty.SplattedDef) bool {
		d.printf("  splatted %s: %+v\n", d.node(hir.HirId{Owner: r.HirOwner, Local: id}), s)
		return true
	})
	r.OffsetOfData().Items(func(id hir.ItemLocalId, fs []ty.OffsetOfField) bool {
		d.printf("  offset_of %s:", d.node(hir.HirId{Owner: r.HirOwner, Local: id}))
		for _, f := range fs {
			d.printf(" (%s, %d, %d)", d.ty(f.Container), f.Variant, f.Field)
		}
		d.printf("\n")
		return true
	})
	for _, c := range r.ClosuresWithCaptures() {
		d.printf("  captures %s:\n", tcx.DefPathStr(c))
		for _, p := range r.ClosureMinCapturesFlattened(c) {
			d.printf("    %s %v mut=%v ty=%s\n", p.ToString(), p.Info.CaptureKind, p.Mutability == ty.Mut, d.ty(p.Place.Ty()))
		}
	}
	for _, h := range r.HiddenTypes {
		d.printf("  hidden %s = %s\n", tcx.DefPathStr(h.Def), d.ty(h.Ty))
	}
	return d.b.String()
}

type dumper struct {
	tcx *middle.Ctxt
	r   *ty.TypeckResults
	b   strings.Builder
}

func (d *dumper) printf(format string, args ...any) { fmt.Fprintf(&d.b, format, args...) }

func (d *dumper) ty(t *ty.Ty) string { return ty.Print(d.tcx, t) }

func (d *dumper) args(a ty.GenericArgs) string {
	parts := make([]string, a.Len())
	for i, x := range a.Slice() {
		if x.IsType() {
			parts[i] = d.ty(x.Ty())
		} else {
			parts[i] = ty.PrintConst(d.tcx, x.Const())
		}
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// node describes a HIR node: its kind, position and a source snippet.
func (d *dumper) node(id hir.HirId) string {
	n := d.tcx.HirNode(id)
	kind := fmt.Sprintf("%T", n)
	switch n := n.(type) {
	case *hir.Expr:
		kind = strings.TrimPrefix(fmt.Sprintf("%T", n.Kind), "*hir.")
	case *hir.Pat:
		kind = strings.TrimPrefix(fmt.Sprintf("%T", n.Kind), "*hir.")
	default:
		kind = strings.TrimPrefix(kind, "*hir.")
	}
	sp := hir.NodeSpan(n)
	sm := d.tcx.Sess().Sources
	loc := "?"
	snippet := ""
	if sm != nil && !sp.IsDummy() {
		if f := sm.File(sp.Lo); f != nil {
			line, col := f.LineCol(sp.Lo)
			loc = fmt.Sprintf("%d:%d", line, col)
		}
		snippet = strings.Join(strings.Fields(sm.Text(sp)), " ")
		if len(snippet) > 40 {
			snippet = snippet[:37] + "..."
		}
	}
	return fmt.Sprintf("%s@%s `%s`", kind, loc, snippet)
}
