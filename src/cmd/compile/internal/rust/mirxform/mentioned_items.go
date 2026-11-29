package mirxform

import (
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
	"cmd/compile/internal/rust/ty"
)

// passMentionedItems records in body.MentionedItems the callees, dropped
// types, vtable-creating unsizing casts, closure-to-fn-pointer and
// reification casts of the body, still generic, so that the mono
// collector visits them even when optimizations remove their uses (rustc
// MentionedItems). Required: if skipped, the collector assumes nothing
// was mentioned.
var passMentionedItems = &pass{name: "MentionedItems", run: mentionedItems}

func mentionedItems(tcx *middle.Ctxt, body *mir.Body) {
	v := &mentionedItemsVisitor{tcx: tcx, body: body}
	mir.WalkBody(v, body)
	body.MentionedItems = v.items
}

// mentionedItemsVisitor is kept in sync with the mono collector's visitor:
// it visits the same places but records generic items instead of mono
// items.
type mentionedItemsVisitor struct {
	mir.VisitorBase
	tcx   *middle.Ctxt
	body  *mir.Body
	items []mir.Spanned[mir.MentionedItem]
}

func (v *mentionedItemsVisitor) push(m mir.MentionedItem, loc mir.Location) {
	v.items = append(v.items, mir.Spanned[mir.MentionedItem]{Node: m, Span: v.body.SourceInfoAt(loc).Span})
}

func (v *mentionedItemsVisitor) VisitTerminator(t *mir.Terminator, loc mir.Location) {
	mir.SuperTerminator(v, t, loc)
	switch k := t.Kind.(type) {
	case *mir.Call:
		v.push(mir.MentionedItem{Kind: mir.MentionedFn, Ty: mirutil.OperandTy(v.tcx, v.body.LocalDecls, &k.Func)}, loc)
	case *mir.TailCall:
		v.push(mir.MentionedItem{Kind: mir.MentionedFn, Ty: mirutil.OperandTy(v.tcx, v.body.LocalDecls, &k.Func)}, loc)
	case *mir.Drop:
		v.push(mir.MentionedItem{Kind: mir.MentionedDrop, Ty: mirutil.PlaceTyOf(v.tcx, v.body.LocalDecls, k.Place).Ty}, loc)
	case *mir.InlineAsm:
		for i := range k.Operands {
			if op := &k.Operands[i]; op.Kind == mir.AsmOpSymFn {
				v.push(mir.MentionedItem{Kind: mir.MentionedFn, Ty: op.Const.Ty()}, loc)
			}
		}
	}
}

func (v *mentionedItemsVisitor) VisitRvalue(rv mir.Rvalue, loc mir.Location) {
	mir.SuperRvalue(v, rv, loc)
	c, ok := rv.(*mir.Cast)
	if !ok || c.Kind.Kind != mir.CastPointerCoercion {
		return
	}
	switch c.Kind.Coercion.Kind {
	case ty.Unsize:
		// The types are not monomorphized yet, so record everything that
		// may involve a vtable; only &str/&[T] unsizing of arrays cannot.
		src := mirutil.OperandTy(v.tcx, v.body.LocalDecls, &c.Operand)
		if !isArrayToSliceUnsize(src, c.Ty) {
			v.push(mir.MentionedItem{Kind: mir.MentionedUnsizeCast, Ty: src, Target: c.Ty}, loc)
		}
	case ty.ClosureFnPointer:
		v.push(mir.MentionedItem{Kind: mir.MentionedClosure, Ty: mirutil.OperandTy(v.tcx, v.body.LocalDecls, &c.Operand)}, loc)
	case ty.ReifyFnPointer:
		v.push(mir.MentionedItem{Kind: mir.MentionedFn, Ty: mirutil.OperandTy(v.tcx, v.body.LocalDecls, &c.Operand)}, loc)
	}
}

// isArrayToSliceUnsize reports whether an unsizing cast from src to dst
// turns a pointer to an array into a pointer to str or a slice.
func isArrayToSliceUnsize(src, dst *ty.Ty) bool {
	s, ok1 := src.BuiltinDeref(true)
	d, ok2 := dst.BuiltinDeref(true)
	return ok1 && ok2 && s.Kind() == ty.Array && (d.Kind() == ty.Str || d.Kind() == ty.Slice)
}
