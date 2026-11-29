package builtinmac

import (
	"slices"
	"strconv"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/fmtparse"
	"cmd/compile/internal/rust/syntax"
)

// This file ports rustc_builtin_macros/src/format.rs: `format_args!`,
// `format_args_nl!` and `const_format_args!`. The expansion is a
// syntax.FormatArgs expression; AST lowering later turns it into a
// `core::fmt::Arguments` value. Lints (named arguments used positionally)
// and suggestions (format_foreign.rs) are dropped; the first error rustc
// would emit is returned.

// formatMacroInput is the parsed `(literal, arg, name = arg, ...)` syntax
// (rustc's MacroInput).
type formatMacroInput struct {
	fmtstr *syntax.Expr
	args   syntax.FormatArguments
	// isDirectLiteral says whether the first argument was a literal (and
	// not a macro call to expand eagerly); only then are implicit captures
	// allowed (RFC 2795).
	isDirectLiteral bool
}

// parseFormatArgs is rustc's format.rs `parse_args`.
func parseFormatArgs(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (*formatMacroInput, error) {
	p := cx.NewParser(ts)

	var fmtstr *syntax.Expr
	var err error
	switch t := p.Token(); {
	case t.Kind == syntax.TokEOF:
		return nil, errorf(sp, "requires at least a format string argument")
	case t.Kind == syntax.TokLiteral && (t.Lit().Kind == syntax.LitStr || t.Lit().Kind == syntax.LitStrRaw):
		fmtstr, err = p.ParseLiteralMaybeMinus()
	default:
		fmtstr, err = p.ParseExpr()
	}
	if err != nil {
		return nil, err
	}

	in := &formatMacroInput{fmtstr: fmtstr}
	for !p.AtEOF() {
		if !p.Eat(syntax.TokComma) {
			if err := p.Expect(syntax.TokComma); err != nil {
				return nil, err
			}
		}
		// Accept a trailing comma.
		if p.AtEOF() {
			break
		}
		if id, _, ok := p.Token().Ident(); ok && p.LookAhead(1).Kind == syntax.TokEq {
			p.Bump()
			if err := p.Expect(syntax.TokEq); err != nil {
				return nil, err
			}
			expr, err := p.ParseExpr()
			if err != nil {
				return nil, err
			}
			if _, _, dup := in.args.ByName(id.Name); dup {
				return nil, errorf(id.Span, "duplicate argument named `%s`", id.Name)
			}
			in.args.Add(syntax.FormatArgument{
				OriginalSpan: id.Span.To(expr.Span),
				Kind:         syntax.FormatArgumentKind{Kind: syntax.FormatArgNamed, Ident: id},
				Expr:         expr,
			})
			continue
		}
		expr, err := p.ParseExpr()
		if err != nil {
			return nil, err
		}
		if len(in.args.NamedArgs()) != 0 {
			return nil, errorf(expr.Span, "positional arguments cannot follow named arguments")
		}
		in.args.Add(syntax.FormatArgument{
			OriginalSpan: expr.Span,
			Kind:         syntax.FormatArgumentKind{Kind: syntax.FormatArgNormal},
			Expr:         expr,
		})
	}

	_, in.isDirectLiteral = fmtstr.Kind.(*syntax.ExprLit)
	return in, nil
}

// sourceSnippet is rustc's `SourceMap::span_to_snippet`: the source text
// of sp, or false when sp does not lie inside one file whose text is
// available (files imported from upstream metadata may have none).
func (cx *ExtCtxt) sourceSnippet(sp base.Span) (string, bool) {
	if sp.IsDummy() || sp.Hi <= sp.Lo {
		return "", false
	}
	s := cx.SourceMap().Text(sp)
	return s, s != ""
}

// fromInner is rustc's `Span::from_inner`: the part r of sp (byte offsets
// from sp.Lo), keeping sp's hygiene context.
func fromInner(sp base.Span, r fmtparse.Range) base.Span {
	return base.Span{Lo: sp.Lo + base.Pos(r.Start), Hi: sp.Lo + base.Pos(r.End), Ctxt: sp.Ctxt}
}

// strStyleArg converts a string style to rustc_parse_format's
// `Option<usize>` (-1 for cooked strings).
func strStyleArg(s syntax.StrStyle) int {
	if s.Raw {
		return int(s.N)
	}
	return -1
}

// invalidRef is an argument reference to a missing explicit argument.
type invalidRef struct {
	index int
	span  syntax.OptSpan
}

// makeFormatArgs is rustc's `make_format_args`: it parses the template,
// resolves every argument reference (adding implicit captures) and builds
// the FormatArgs node. It returns ErrRetry when the format string is an
// unresolved macro call.
func makeFormatArgs(cx *ExtCtxt, in *formatMacroInput, appendNewline bool) (*syntax.FormatArgs, error) {
	unexpandedFmtSpan := in.fmtstr.Span
	args := &in.args
	isDirectLiteral := in.isDirectLiteral

	fmt, err := cx.ExprToSpannedString(in.fmtstr, "format argument must be a string literal")
	if err != nil {
		return nil, err
	}
	fmtStr := fmt.Symbol
	if appendNewline {
		fmtStr += "\n"
	}
	fmtSpan := fmt.Span

	snippet, hasSnippet := cx.sourceSnippet(unexpandedFmtSpan)
	parser := fmtparse.New(fmtStr, strStyleArg(fmt.Style), snippet, hasSnippet, appendNewline, fmtparse.Format)

	var pieces []fmtparse.Piece
	for {
		piece, ok := parser.Next()
		if !ok || len(parser.Errors) != 0 {
			break
		}
		pieces = append(pieces, piece)
	}

	isSourceLiteral := parser.IsSourceLiteral

	if len(parser.Errors) != 0 {
		e := parser.Errors[0]
		sp := fmtSpan
		if isSourceLiteral {
			sp = fromInner(fmtSpan, e.Span)
		}
		return nil, errorf(sp, "invalid format string: %s", e.Description)
	}

	toSpan := func(r fmtparse.Range) syntax.OptSpan {
		if !isSourceLiteral {
			return syntax.OptSpan{}
		}
		return syntax.SomeSpan(fromInner(fmtSpan, r))
	}
	toSpanPtr := func(r *fmtparse.Range) syntax.OptSpan {
		if r == nil {
			return syntax.OptSpan{}
		}
		return toSpan(*r)
	}

	used := make([]bool, len(args.ExplicitArgs()))
	var invalidRefs []invalidRef

	lookupIndex := func(index int, span syntax.OptSpan, kind syntax.FormatArgPositionKind) syntax.FormatArgPosition {
		pos := syntax.FormatArgPosition{Index: index, Kind: kind, Span: span}
		if _, ok := args.ByIndex(index); ok {
			used[index] = true
			pos.IndexOK = true
		} else {
			invalidRefs = append(invalidRefs, invalidRef{index, span})
		}
		return pos
	}
	lookupName := func(name string, nameSpan, span syntax.OptSpan, kind syntax.FormatArgPositionKind) (syntax.FormatArgPosition, error) {
		pos := syntax.FormatArgPosition{Kind: kind, Span: span, IndexOK: true}
		if index, _, ok := args.ByName(name); ok {
			if index < len(args.ExplicitArgs()) {
				used[index] = true
			}
			pos.Index = index
			return pos, nil
		}
		// Not an explicit argument: an implicit capture.
		sp := fmtSpan
		if nameSpan.Ok {
			sp = nameSpan.Span
		}
		if !isDirectLiteral {
			return pos, errorf(sp, "there is no argument named `%s`", name)
		}
		id := base.Ident{Name: name, Span: sp}
		pos.Index = args.Add(syntax.FormatArgument{
			OriginalSpan: sp,
			Kind:         syntax.FormatArgumentKind{Kind: syntax.FormatArgCaptured, Ident: id},
			Expr:         cx.ExprIdent(sp, id),
		})
		return pos, nil
	}
	count := func(c fmtparse.Count, span syntax.OptSpan, isWidth bool) (*syntax.FormatCount, error) {
		switch c.Kind {
		case fmtparse.CountIs:
			return &syntax.FormatCount{Literal: uint16(c.N)}, nil
		case fmtparse.CountIsName:
			pos, err := lookupName(c.Name, toSpan(c.NameSpan), span, syntax.FormatArgPosNamed)
			return &syntax.FormatCount{IsArg: true, Arg: pos}, err
		case fmtparse.CountIsParam:
			return &syntax.FormatCount{IsArg: true, Arg: lookupIndex(c.N, span, syntax.FormatArgPosNumber)}, nil
		case fmtparse.CountIsStar:
			if isWidth {
				base.Bugf("format_args: `*` width")
			}
			return &syntax.FormatCount{IsArg: true, Arg: lookupIndex(c.N, span, syntax.FormatArgPosImplicit)}, nil
		}
		return nil, nil
	}

	var template []syntax.FormatArgsPiece
	var unfinished strings.Builder
	placeholderIndex := 0

	for i := range pieces {
		arg := pieces[i].Arg
		if arg == nil {
			unfinished.WriteString(pieces[i].Lit)
			continue
		}
		if unfinished.Len() != 0 {
			template = append(template, syntax.FormatArgsPiece{Literal: unfinished.String()})
			unfinished.Reset()
		}

		var span syntax.OptSpan
		if placeholderIndex < len(parser.ArgPlaces) {
			span = toSpan(parser.ArgPlaces[placeholderIndex])
		}
		placeholderIndex++

		positionSpan := toSpan(arg.PositionSpan)
		var argument syntax.FormatArgPosition
		switch arg.Position.Kind {
		case fmtparse.ArgumentImplicitlyIs:
			argument = lookupIndex(arg.Position.Index, positionSpan, syntax.FormatArgPosImplicit)
		case fmtparse.ArgumentIs:
			argument = lookupIndex(arg.Position.Index, positionSpan, syntax.FormatArgPosNumber)
		case fmtparse.ArgumentNamed:
			var err error
			argument, err = lookupName(arg.Position.Name, positionSpan, positionSpan, syntax.FormatArgPosNamed)
			if err != nil {
				return nil, err
			}
		}

		f := &arg.Format
		var alignment syntax.FormatAlignment
		switch f.Align {
		case fmtparse.AlignLeft:
			alignment = syntax.FormatAlignLeft
		case fmtparse.AlignRight:
			alignment = syntax.FormatAlignRight
		case fmtparse.AlignCenter:
			alignment = syntax.FormatAlignCenter
		}

		var formatTrait syntax.FormatTrait
		switch f.Ty {
		case "":
			formatTrait = syntax.FormatDisplay
		case "?":
			formatTrait = syntax.FormatDebug
		case "e":
			formatTrait = syntax.FormatLowerExp
		case "E":
			formatTrait = syntax.FormatUpperExp
		case "o":
			formatTrait = syntax.FormatOctal
		case "p":
			formatTrait = syntax.FormatPointer
		case "b":
			formatTrait = syntax.FormatBinary
		case "x":
			formatTrait = syntax.FormatLowerHex
		case "X":
			formatTrait = syntax.FormatUpperHex
		default:
			sp := fmtSpan
			if f.TySpan != nil {
				sp = fromInner(fmtSpan, *f.TySpan)
			}
			return nil, errorf(sp, "unknown format trait `%s`", f.Ty)
		}

		precision, err := count(f.Precision, toSpanPtr(f.PrecisionSpan), false)
		if err != nil {
			return nil, err
		}
		width, err := count(f.Width, toSpanPtr(f.WidthSpan), true)
		if err != nil {
			return nil, err
		}

		opts := syntax.FormatOptions{
			Width:     width,
			Precision: precision,
			Alignment: alignment,
			Fill:      f.Fill,
			HasFill:   f.HasFill,
			Alternate: f.Alternate,
			ZeroPad:   f.ZeroPad,
		}
		switch f.Sign {
		case fmtparse.SignPlus:
			opts.Sign = syntax.FormatSignPlus
		case fmtparse.SignMinus:
			opts.Sign = syntax.FormatSignMinus
		}
		switch f.DebugHex {
		case fmtparse.DebugHexLower:
			opts.DebugHex = syntax.FormatDebugHexLower
		case fmtparse.DebugHexUpper:
			opts.DebugHex = syntax.FormatDebugHexUpper
		}
		template = append(template, syntax.FormatArgsPiece{Placeholder: &syntax.FormatPlaceholder{
			Argument:      argument,
			Span:          span,
			FormatTrait:   formatTrait,
			FormatOptions: opts,
		}})
	}
	if unfinished.Len() != 0 {
		template = append(template, syntax.FormatArgsPiece{Literal: unfinished.String()})
	}

	if len(invalidRefs) != 0 {
		return nil, reportInvalidReferences(invalidRefs, template, fmtSpan, args, parser)
	}

	var unused []syntax.FormatArgument
	for i, u := range used {
		if !u {
			unused = append(unused, args.ExplicitArgs()[i])
		}
	}
	if len(unused) != 0 {
		return nil, reportMissingPlaceholders(unused, used, args, pieces, fmtSpan)
	}

	return &syntax.FormatArgs{
		Span:            fmtSpan,
		Template:        template,
		Arguments:       *args,
		UncookedFmtStr:  fmt.Uncooked,
		IsSourceLiteral: isSourceLiteral,
	}, nil
}

// reportMissingPlaceholders is rustc's `report_missing_placeholders`
// reduced to its primary message: unused explicit arguments, or redundant
// arguments that duplicate an inline capture (`format!("{x}", x)`).
func reportMissingPlaceholders(unused []syntax.FormatArgument, used []bool, args *syntax.FormatArguments,
	pieces []fmtparse.Piece, fmtSpan base.Span) error {
	// report_redundant_format_arguments: unused unnamed arguments that are
	// simple paths named like an inline `{name}` placeholder.
	var names []string
	for i := range pieces {
		if a := pieces[i].Arg; a != nil && a.Position.Kind == fmtparse.ArgumentNamed {
			names = append(names, a.Position.Name)
		}
	}
	if len(names) != 0 {
		var redundant []base.Span
		unnamed := args.UnnamedArgs()
		for i := len(unnamed) - 1; i >= 0; i-- {
			binding, ok := simplePathName(unnamed[i].Expr)
			if !ok || used[i] {
				continue
			}
			for _, n := range names {
				if n == binding {
					redundant = append(redundant, unnamed[i].Expr.Span)
					break
				}
			}
		}
		switch len(redundant) {
		case 0:
		case 1:
			return errorf(redundant[0], "redundant argument")
		default:
			return errorf(redundant[0], "redundant arguments")
		}
	}
	if len(unused) == 1 {
		if unused[0].Kind.Kind == syntax.FormatArgNamed {
			return errorf(unused[0].Expr.Span, "named argument never used")
		}
		return errorf(unused[0].Expr.Span, "argument never used")
	}
	return errorf(unused[0].Expr.Span, "multiple unused formatting arguments")
}

// simplePathName is `expr.to_ty()` followed by `TyKind::is_simple_path`:
// the name of a one-segment path expression without generic arguments.
func simplePathName(e *syntax.Expr) (string, bool) {
	p, ok := e.Kind.(*syntax.ExprPath)
	if !ok || p.QSelf != nil || len(p.Path.Segments) != 1 || p.Path.Segments[0].Args != nil {
		return "", false
	}
	return p.Path.Segments[0].Ident.Name, true
}

// reportInvalidReferences is rustc's `report_invalid_references` reduced
// to its primary message.
func reportInvalidReferences(invalidRefs []invalidRef, template []syntax.FormatArgsPiece, fmtSpan base.Span,
	args *syntax.FormatArguments, parser *fmtparse.Parser) error {
	var numArgsDesc string
	switch n := len(args.ExplicitArgs()); n {
	case 0:
		numArgsDesc = "no arguments were given"
	case 1:
		numArgsDesc = "there is 1 argument"
	default:
		numArgsDesc = "there are " + strconv.Itoa(n) + " arguments"
	}

	isNumberArg := func(c *syntax.FormatCount) bool {
		return c != nil && c.IsArg && c.Arg.Kind == syntax.FormatArgPosNumber
	}
	noNumeric := true
	for _, piece := range template {
		if ph := piece.Placeholder; ph != nil && (ph.Argument.Kind == syntax.FormatArgPosNumber ||
			isNumberArg(ph.FormatOptions.Precision) || isNumberArg(ph.FormatOptions.Width)) {
			noNumeric = false
			break
		}
	}

	if noNumeric {
		var spans []base.Span
		numPlaceholders := 0
		for _, piece := range template {
			ph := piece.Placeholder
			if ph == nil {
				continue
			}
			var placeholder syntax.OptSpan
			if pr := ph.FormatOptions.Precision; pr != nil && pr.IsArg && pr.Arg.Kind == syntax.FormatArgPosImplicit {
				placeholder = pr.Arg.Span
				numPlaceholders++
			}
			if ph.Argument.Kind == syntax.FormatArgPosImplicit {
				placeholder = ph.Span
				numPlaceholders++
			}
			if placeholder.Ok {
				spans = append(spans, placeholder.Span)
			}
		}
		sp := fmtSpan
		if len(spans) != 0 {
			sp = spans[0]
		}
		noun := "arguments"
		if numPlaceholders == 1 {
			noun = "argument"
		}
		return errorf(sp, "%d positional %s in format string, but %s", numPlaceholders, noun, numArgsDesc)
	}

	indexes := make([]int, 0, len(invalidRefs))
	for _, r := range invalidRefs {
		indexes = append(indexes, r.index)
	}
	slices.Sort(indexes)
	indexes = slices.Compact(indexes)
	sp := fmtSpan
	if parser.IsSourceLiteral && len(parser.ArgPlaces) != 0 {
		for _, r := range invalidRefs {
			if r.span.Ok {
				sp = r.span.Span
				break
			}
		}
	}
	strs := make([]string, len(indexes))
	for i, x := range indexes {
		strs[i] = strconv.Itoa(x)
	}
	list := strs[0]
	if len(strs) > 1 {
		list = strings.Join(strs[:len(strs)-1], ", ") + " and " + strs[len(strs)-1]
	}
	plural := ""
	if len(indexes) != 1 {
		plural = "s"
	}
	return errorf(sp, "invalid reference to positional argument%s %s (%s)", plural, list, numArgsDesc)
}

// expandFormatArgsImpl is rustc's `expand_format_args_impl`.
func expandFormatArgsImpl(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream, nl bool) (MacResult, error) {
	sp = cx.WithDefSiteCtxt(sp)
	in, err := parseFormatArgs(cx, sp, ts)
	if err != nil {
		return nil, err
	}
	fa, err := makeFormatArgs(cx, in, nl)
	if err != nil {
		return nil, err
	}
	return EagerExpr(cx.Expr(sp, fa)), nil
}

// expandFormatArgs expands `format_args!` and `const_format_args!`.
func expandFormatArgs(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	return expandFormatArgsImpl(cx, sp, ts, false)
}

// expandFormatArgsNl expands `format_args_nl!`.
func expandFormatArgsNl(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	return expandFormatArgsImpl(cx, sp, ts, true)
}
