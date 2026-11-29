package lower

import (
	"encoding/binary"
	"strconv"
	"unicode/utf8"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_ast_lowering/src/format.rs: `format_args!` into
// `fmt::Arguments` construction with the bytecode template, after
// flattening nested `format_args!` and inlining literal arguments
// (-Zflatten-format-args, on by default).

// fmtArgs is a mutable copy of a syntax.FormatArgs.
type fmtArgs struct {
	span     base.Span
	template []syntax.FormatArgsPiece
	args     []syntax.FormatArgument
}

func copyFmtArgs(f *syntax.FormatArgs) *fmtArgs {
	out := &fmtArgs{span: f.Span, template: make([]syntax.FormatArgsPiece, len(f.Template))}
	for i, p := range f.Template {
		if p.Placeholder != nil {
			ph := *p.Placeholder
			if ph.FormatOptions.Width != nil {
				w := *ph.FormatOptions.Width
				ph.FormatOptions.Width = &w
			}
			if ph.FormatOptions.Precision != nil {
				pr := *ph.FormatOptions.Precision
				ph.FormatOptions.Precision = &pr
			}
			p.Placeholder = &ph
		}
		out.template[i] = p
	}
	out.args = append([]syntax.FormatArgument(nil), f.Arguments.AllArgs()...)
	return out
}

func forAllArgumentIndexes(template []syntax.FormatArgsPiece, f func(*int)) {
	for _, p := range template {
		ph := p.Placeholder
		if ph == nil {
			continue
		}
		if ph.Argument.IndexOK {
			f(&ph.Argument.Index)
		}
		if w := ph.FormatOptions.Width; w != nil && w.IsArg && w.Arg.IndexOK {
			f(&w.Arg.Index)
		}
		if pr := ph.FormatOptions.Precision; pr != nil && pr.IsArg && pr.Arg.IndexOK {
			f(&pr.Arg.Index)
		}
	}
}

func (lc *loweringContext) lowerFormatArgs(sp base.Span, f *syntax.FormatArgs) hir.ExprKind {
	allowConst := len(f.Arguments.AllArgs()) == 0
	reason := base.DesugaringFormatLiteralExpanded
	if f.IsSourceLiteral {
		reason = base.DesugaringFormatLiteral
	}
	sp = lc.markSpanWithReason(reason, sp)
	fa := copyFmtArgs(f)
	flattenFormatArgs(fa)
	inlineLiterals(fa)
	return lc.expandFormatArgs(sp, fa, allowConst)
}

func peelFormatArgs(e *syntax.Expr) (*syntax.FormatArgs, bool) {
	for {
		switch k := e.Kind.(type) {
		case *syntax.ExprParen:
			e = k.Expr
		case *syntax.ExprAddrOf:
			if k.Kind != syntax.BorrowRef {
				return nil, false
			}
			e = k.Expr
		case *syntax.FormatArgs:
			return k, true
		default:
			return nil, false
		}
	}
}

// flattenFormatArgs turns `format_args!("a {}", format_args!("b{}", x))`
// into `format_args!("a b{}", x)`.
func flattenFormatArgs(fa *fmtArgs) {
	for i := 0; i < len(fa.template); {
		ph := fa.template[i].Placeholder
		var inner *syntax.FormatArgs
		ok := ph != nil && (ph.FormatTrait == syntax.FormatDisplay || ph.FormatTrait == syntax.FormatDebug) && ph.Argument.IndexOK
		var argIndex int
		if ok {
			argIndex = ph.Argument.Index
			inner, ok = peelFormatArgs(fa.args[argIndex].Expr)
		}
		if ok {
			for j, p := range fa.template {
				if j != i && p.Placeholder != nil && p.Placeholder.Argument.IndexOK && p.Placeholder.Argument.Index == argIndex {
					ok = false
					break
				}
			}
		}
		if !ok {
			i++
			continue
		}
		in := copyFmtArgs(inner)
		remaining := append([]syntax.FormatArgument(nil), fa.args[argIndex+1:]...)
		oldOffset := argIndex + 1
		args := append(fa.args[:argIndex:argIndex], in.args...)
		newOffset := len(args)
		args = append(args, remaining...)
		fa.args = args
		forAllArgumentIndexes(fa.template, func(idx *int) {
			if *idx >= oldOffset {
				*idx = *idx - oldOffset + newOffset
			}
		})
		rest := append([]syntax.FormatArgsPiece(nil), fa.template[i+1:]...)
		forAllArgumentIndexes(in.template, func(idx *int) { *idx += argIndex })
		tmpl := append(fa.template[:i:i], in.template...)
		fa.template = append(tmpl, rest...)
	}
}

// tryInlineLit returns the text of a string or (in range) integer literal.
func tryInlineLit(l syntax.Lit) (string, bool) {
	v, err := syntax.LitValueFromToken(l)
	if err != nil {
		return "", false
	}
	switch v.Kind {
	case syntax.LvStr:
		return v.Str, true
	case syntax.LvInt:
		var max uint64
		switch v.IntTy.Kind {
		case syntax.LitIntUnsuffixed:
			max = 1<<31 - 1
		case syntax.LitIntSigned:
			max = [...]uint64{1<<63 - 1, 1<<7 - 1, 1<<15 - 1, 1<<31 - 1, 1<<63 - 1, 0}[v.IntTy.Int]
			if v.IntTy.Int == syntax.I128 {
				if v.Int.Hi < 1<<63 {
					return v.Int.String(), true
				}
				return "", false
			}
		case syntax.LitIntUnsigned:
			if v.IntTy.Uint == syntax.U128 {
				return v.Int.String(), true
			}
			max = [...]uint64{^uint64(0), 1<<8 - 1, 1<<16 - 1, 1<<32 - 1, ^uint64(0), 0}[v.IntTy.Uint]
		}
		if v.Int.Hi == 0 && v.Int.Lo <= max {
			return v.Int.String(), true
		}
	}
	return "", false
}

// inlineLiterals turns `format_args!("{} {}", "a", 1)` into
// `format_args!("a 1")`.
func inlineLiterals(fa *fmtArgs) {
	wasInlined := make([]bool, len(fa.args))
	inlinedAny := false
	for i, p := range fa.template {
		ph := p.Placeholder
		if ph == nil || !ph.Argument.IndexOK || ph.FormatTrait != syntax.FormatDisplay || ph.FormatOptions != (syntax.FormatOptions{}) {
			continue
		}
		lit, ok := fa.args[ph.Argument.Index].Expr.PeelParensAndRefs().Kind.(*syntax.ExprLit)
		if !ok {
			continue
		}
		s, ok := tryInlineLit(lit.Lit)
		if !ok {
			continue
		}
		fa.template[i] = syntax.FormatArgsPiece{Literal: s}
		wasInlined[ph.Argument.Index] = true
		inlinedAny = true
	}
	if !inlinedAny {
		return
	}
	remove := wasInlined
	forAllArgumentIndexes(fa.template, func(idx *int) { remove[*idx] = false })
	args := fa.args[:0:0]
	indexMap := make([]int, len(remove))
	n := 0
	for i, r := range remove {
		indexMap[i] = n
		if !r {
			args = append(args, fa.args[i])
			n++
		}
	}
	fa.args = args
	forAllArgumentIndexes(fa.template, func(idx *int) { *idx = indexMap[*idx] })
}

// argKey is an (argument, argument type) pair of the argument map.
type argKey struct {
	index int // -1 for a missing argument
	usize bool
	trait syntax.FormatTrait
}

// argMap is an insertion-ordered map from argKey to the latest span.
type argMap struct {
	keys  []argKey
	spans []syntax.OptSpan
	index map[argKey]int
}

func (m *argMap) insertFull(k argKey, sp syntax.OptSpan) int {
	if i, ok := m.index[k]; ok {
		m.spans[i] = sp
		return i
	}
	if m.index == nil {
		m.index = map[argKey]int{}
	}
	m.index[k] = len(m.keys)
	m.keys = append(m.keys, k)
	m.spans = append(m.spans, sp)
	return len(m.keys) - 1
}

func argPosIndex(p syntax.FormatArgPosition) int {
	if p.IndexOK {
		return p.Index
	}
	return -1
}

func makeCount(c *syntax.FormatCount, m *argMap) (bool, uint16) {
	if !c.IsArg {
		return false, c.Literal
	}
	return true, uint16(m.insertFull(argKey{index: argPosIndex(c.Arg), usize: true}, c.Arg.Span))
}

// floorCharBoundary is str::floor_char_boundary.
func floorCharBoundary(s string, n int) int {
	if n >= len(s) {
		return len(s)
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return n
}

var argumentCtorNames = [...]string{
	syntax.FormatDisplay: "new_display", syntax.FormatDebug: "new_debug", syntax.FormatLowerExp: "new_lower_exp",
	syntax.FormatUpperExp: "new_upper_exp", syntax.FormatOctal: "new_octal", syntax.FormatPointer: "new_pointer",
	syntax.FormatBinary: "new_binary", syntax.FormatLowerHex: "new_lower_hex", syntax.FormatUpperHex: "new_upper_hex",
}

func (lc *loweringContext) makeArgument(sp base.Span, arg *hir.Expr, k argKey) *hir.Expr {
	name := "from_usize"
	if !k.usize {
		name = argumentCtorNames[k.trait]
	}
	newFn := lc.exprLangItemTypeRelative(sp, middle.LangItemFormatArgument, name)
	return lc.exprCall(sp, newFn, []*hir.Expr{arg})
}

func (lc *loweringContext) expandFormatArgs(macsp base.Span, fa *fmtArgs, allowConst bool) hir.ExprKind {
	var am argMap
	var incomplete []byte
	implicitArgIndex := 0
	var bytecode []byte
	template := fa.template
	if len(template) == 0 {
		template = []syntax.FormatArgsPiece{{Literal: ""}}
	}
	for i, piece := range template {
		if piece.Placeholder == nil {
			if i+1 < len(template) && template[i+1].Placeholder == nil {
				incomplete = append(incomplete, piece.Literal...)
				continue
			}
			s := piece.Literal
			if len(incomplete) != 0 {
				incomplete = append(incomplete, piece.Literal...)
				s = string(incomplete)
			}
			if i+1 == len(template) && len(bytecode) == 0 {
				name := "from_str_nonconst"
				if allowConst {
					name = "from_str"
				}
				fromStr := lc.exprLangItemTypeRelative(macsp, middle.LangItemFormatArguments, name)
				str := lc.exprStr(fa.span, s)
				return alloc(lc.a.NewExprCall(), hir.ExprCall{Fn: fromStr, Args: []*hir.Expr{str}})
			}
			for len(s) != 0 {
				n := floorCharBoundary(s, 0xFFFF)
				if n < 0x80 {
					bytecode = append(bytecode, byte(n))
				} else {
					bytecode = append(bytecode, 0x80)
					bytecode = binary.LittleEndian.AppendUint16(bytecode, uint16(n))
				}
				bytecode = append(bytecode, s[:n]...)
				s = s[n:]
			}
			incomplete = incomplete[:0]
			continue
		}
		p := piece.Placeholder
		start := len(bytecode)
		bytecode = append(bytecode, 0xC0)
		position := am.insertFull(argKey{index: argPosIndex(p.Argument), trait: p.FormatTrait}, p.Span)
		o := &p.FormatOptions
		var align uint32
		switch o.Alignment {
		case syntax.FormatAlignLeft:
			align = 0
		case syntax.FormatAlignRight:
			align = 1
		case syntax.FormatAlignCenter:
			align = 2
		default:
			align = 3
		}
		fill := uint32(' ')
		if o.HasFill {
			fill = uint32(o.Fill)
		}
		b := func(c bool) uint32 {
			if c {
				return 1
			}
			return 0
		}
		flags := fill | b(o.Sign == syntax.FormatSignPlus)<<21 | b(o.Sign == syntax.FormatSignMinus)<<22 |
			b(o.Alternate)<<23 | b(o.ZeroPad)<<24 | b(o.DebugHex == syntax.FormatDebugHexLower)<<25 |
			b(o.DebugHex == syntax.FormatDebugHexUpper)<<26 | b(o.Width != nil)<<27 | b(o.Precision != nil)<<28 | align<<29
		if flags != 0x6000_0020 {
			bytecode[start] |= 1
			bytecode = binary.LittleEndian.AppendUint32(bytecode, flags)
			if o.Width != nil {
				ind, val := makeCount(o.Width, &am)
				if ind || val != 0 {
					bytecode[start] |= 1<<1 | byte(b(ind))<<4
					bytecode = binary.LittleEndian.AppendUint16(bytecode, val)
				}
			}
			if o.Precision != nil {
				ind, val := makeCount(o.Precision, &am)
				if ind || val != 0 {
					bytecode[start] |= 1<<2 | byte(b(ind))<<5
					bytecode = binary.LittleEndian.AppendUint16(bytecode, val)
				}
			}
		}
		if implicitArgIndex != position {
			bytecode[start] |= 1 << 3
			bytecode = binary.LittleEndian.AppendUint16(bytecode, uint16(position))
		}
		implicitArgIndex = position + 1
	}
	bytecode = append(bytecode, 0)
	if len(am.keys) > 0xFFFF {
		base.Bugf("too many format arguments")
	}

	arguments := fa.args
	var lets []*hir.Stmt
	var args *hir.Expr
	if len(arguments) == 0 {
		args = lc.expr(macsp, alloc(lc.a.NewExprArray(), hir.ExprArray{}))
	} else {
		argsIdent := base.Ident{Name: "args", Span: macsp}
		argsPat, argsHirId := lc.patIdent(macsp, argsIdent)
		elems := lc.a.SlicePExpr(len(arguments))
		for i, a := range arguments {
			ae := lc.lowerExpr(a.Expr)
			elems[i] = lc.expr(a.Expr.Span.WithCtxt(macsp.Ctxt), alloc(lc.a.NewExprAddrOf(), hir.ExprAddrOf{Kind: hir.BorrowRef, Mutbl: hir.Not, Expr: ae}))
		}
		tuple := lc.expr(macsp, alloc(lc.a.NewExprTup(), hir.ExprTup{Elems: elems}))
		let1 := lc.stmtSuperLetPat(macsp, argsPat, tuple)

		list := lc.a.SlicePExpr(len(am.keys))
		for j, k := range am.keys {
			if k.index < 0 || k.index >= len(arguments) {
				base.Bugf("missing format_args argument")
			}
			a := &arguments[k.index]
			psp := a.Expr.Span
			if am.spans[j].Ok {
				psp = am.spans[j].Span
			}
			psp = psp.WithCtxt(macsp.Ctxt)
			argSpan := a.Expr.Span.WithCtxt(macsp.Ctxt)
			if a.Kind.Kind == syntax.FormatArgCaptured {
				argSpan = psp
			}
			identExpr := lc.exprIdent(macsp, argsIdent, argsHirId)
			field := lc.expr(argSpan, alloc(lc.a.NewExprFieldAccess(), hir.ExprFieldAccess{Expr: identExpr, Field: base.Ident{Name: strconv.Itoa(k.index), Span: macsp}}))
			list[j] = lc.makeArgument(psp, field, k)
		}
		arr := lc.expr(macsp, alloc(lc.a.NewExprArray(), hir.ExprArray{Elems: list}))
		argsPat2, argsHirId2 := lc.patIdent(macsp, argsIdent)
		let2 := lc.stmtSuperLetPat(macsp, argsPat2, arr)
		lets = []*hir.Stmt{let1, let2}
		args = lc.exprIdent(macsp, argsIdent, argsHirId2)
	}
	tmpl := lc.exprByteStr(macsp, bytecode)
	newFn := lc.exprLangItemTypeRelative(macsp, middle.LangItemFormatArguments, "new")
	argsRef := lc.exprRef(macsp, args)
	call := lc.exprCall(macsp, newFn, []*hir.Expr{tmpl, argsRef})
	blk := alloc(lc.a.NewExprBlock(), hir.ExprBlock{Block: alloc(lc.a.NewBlock(), hir.Block{Expr: call, HirId: lc.nextId(),
		Rules: hir.BlockCheckMode{Unsafe: true, Source: hir.CompilerGenerated}, Span: macsp})})
	if len(lets) == 0 {
		return blk
	}
	ce := lc.expr(macsp, blk)
	return alloc(lc.a.NewExprBlock(), hir.ExprBlock{Block: lc.blockAll(macsp, lets, ce)})
}
