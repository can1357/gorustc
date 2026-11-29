package builtinmac

import (
	"path/filepath"
	"strings"
	"unicode/utf8"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports source_util.rs: `line!`, `column!`, `file!`,
// `stringify!`, `module_path!`, `include!`, `include_str!`,
// `include_bytes!`.

// charPos returns the file, the 1-based line and the 0-based column in
// characters (rustc's `lookup_char_pos`) of p. It reads only the source
// map's line table and text; when the text of the line is unavailable (a
// file imported from metadata without source), the column counts bytes.
func charPos(sm *base.SourceMap, p base.Pos) (*base.SourceFile, int, int) {
	f := sm.File(p)
	if f == nil {
		return nil, 0, 0
	}
	line, col := f.LineCol(p)
	lineStart := p - base.Pos(col-1)
	if lineStart == p {
		return f, line, 0
	}
	text := sm.Text(base.Span{Lo: lineStart, Hi: p})
	if text == "" {
		return f, line, col - 1
	}
	return f, line, utf8.RuneCountInString(text)
}

// expandLine expands `line!()` to the line of the topmost invocation.
func expandLine(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	sp = cx.WithDefSiteCtxt(sp)
	if err := checkZeroTTs(sp, ts, "line!"); err != nil {
		return nil, err
	}
	topmost := cx.topmost(sp)
	_, line, _ := charPos(cx.SourceMap(), topmost.Lo)
	return EagerExpr(cx.ExprU32(topmost, uint32(line))), nil
}

// expandColumn expands `column!()` to the 1-based column (in characters)
// of the topmost invocation.
func expandColumn(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	sp = cx.WithDefSiteCtxt(sp)
	if err := checkZeroTTs(sp, ts, "column!"); err != nil {
		return nil, err
	}
	topmost := cx.topmost(sp)
	_, _, col := charPos(cx.SourceMap(), topmost.Lo)
	return EagerExpr(cx.ExprU32(topmost, uint32(col)+1)), nil
}

// expandFile expands `file!()` to the display name of the file of the
// topmost invocation.
func expandFile(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	sp = cx.WithDefSiteCtxt(sp)
	if err := checkZeroTTs(sp, ts, "file!"); err != nil {
		return nil, err
	}
	topmost := cx.topmost(sp)
	f := cx.SourceMap().File(topmost.Lo)
	if f == nil {
		base.Bugf("file!: invocation span outside any source file")
	}
	return EagerExpr(cx.ExprStr(topmost, cx.Host.FileDisplayName(f))), nil
}

// topmost is `cx.expansion_cause().unwrap_or(sp)`.
func (cx *ExtCtxt) topmost(sp base.Span) base.Span {
	if c, ok := cx.ExpansionCause(); ok {
		return c
	}
	return sp
}

// expandStringify expands `stringify!(tts)` to the pretty-printed tokens.
func expandStringify(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	sp = cx.WithDefSiteCtxt(sp)
	s := syntax.TTsToString(ts, cx.spanEdition)
	return EagerExpr(cx.ExprStr(sp, s)), nil
}

// expandModulePath expands `module_path!()` to the current module path
// joined with `::`.
func expandModulePath(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	sp = cx.WithDefSiteCtxt(sp)
	if err := checkZeroTTs(sp, ts, "module_path!"); err != nil {
		return nil, err
	}
	return EagerExpr(cx.ExprStr(sp, joinPathIdents(cx.Host.ModPath()))), nil
}

// joinPathIdents is rustc's `join_path_idents`: idents joined by `::`, a
// leading path root rendered as the empty string.
func joinPathIdents(ids []base.Ident) string {
	var sb strings.Builder
	for i, id := range ids {
		if i > 0 {
			sb.WriteString("::")
		}
		if id.Name != syntax.KwPathRoot {
			sb.WriteString(id.Name)
		}
	}
	return sb.String()
}

// expandInclude expands `include!("path")`: the file is parsed as an
// expression or as items depending on the invocation's position.
func expandInclude(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	sp = cx.WithDefSiteCtxt(sp)
	p, err := cx.getSingleStrFromTTs(sp, ts, "include!")
	if err != nil {
		return nil, err
	}
	path, err := cx.Host.ResolvePath(p, sp)
	if err != nil {
		return nil, errorf(sp, "%s", err.Error())
	}
	// `mod bar;` inside the included file resolves relative to its
	// directory.
	cx.Host.SetIncludeDir(filepath.Dir(path))
	return &expandIncludeResult{cx: cx, path: path, span: sp}, nil
}

// expandIncludeResult is rustc's ExpandInclude: the included file is
// parsed when the position of the invocation is known.
type expandIncludeResult struct {
	cx   *ExtCtxt
	path string
	span base.Span
}

// Make implements MacResult: expression positions parse one expression
// (trailing tokens are only linted by rustc), item positions parse items
// until EOF. Other positions are rejected as by rustc.
func (r *expandIncludeResult) Make(k AstFragmentKind) (AstFragment, bool, error) {
	switch k {
	case FragOptExpr, FragExpr, FragMethodReceiverExpr, FragStmts, FragItems:
	default:
		return AstFragment{}, false, nil
	}
	f, err := r.cx.Host.LoadSourceFile(r.path)
	if err != nil {
		return AstFragment{}, false, errorf(r.span, "couldn't read `%s`: %v", r.path, err)
	}
	ts, err := syntax.LexFile(f)
	if err != nil {
		return AstFragment{}, false, err
	}
	p := r.cx.NewParser(ts)
	if k == FragItems {
		// StripTokens::ShebangAndFrontmatter is done by the lexer for
		// every file.
		var items []*syntax.Item
		for {
			it, err := p.ParseItem()
			if err != nil {
				return AstFragment{}, false, err
			}
			if it == nil {
				break
			}
			items = append(items, it)
		}
		if !p.AtEOF() {
			return AstFragment{}, false, errorf(p.Token().Span, "expected item, found %s",
				syntax.TokenKindString(p.Token()))
		}
		return AstFragment{Kind: k, Items: items}, true, nil
	}
	e, err := p.ParseExpr()
	if err != nil {
		return AstFragment{}, false, err
	}
	if k == FragStmts {
		return AstFragment{Kind: k, Stmts: makeStmtsDefault(e)}, true, nil
	}
	return AstFragment{Kind: k, Expr: e}, true, nil
}

// expandIncludeStr expands `include_str!("path")` to a string literal.
func expandIncludeStr(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	sp = cx.WithDefSiteCtxt(sp)
	path, _, err := cx.getSingleStrSpannedFromTTs(sp, ts, "include_str!")
	if err != nil {
		return nil, err
	}
	b, bsp, err := cx.loadBinaryFile(path, sp)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(b) {
		return nil, errorf(sp, "`%s` wasn't a utf-8 file", path)
	}
	return EagerExpr(cx.ExprStr(cx.WithDefSiteCtxt(bsp), string(b))), nil
}

// expandIncludeBytes expands `include_bytes!("path")` to the file's bytes.
func expandIncludeBytes(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	sp = cx.WithDefSiteCtxt(sp)
	path, _, err := cx.getSingleStrSpannedFromTTs(sp, ts, "include_bytes!")
	if err != nil {
		return nil, err
	}
	b, _, err := cx.loadBinaryFile(path, sp)
	if err != nil {
		return nil, err
	}
	return EagerExpr(cx.Expr(sp, &syntax.ExprIncludedBytes{Bytes: b})), nil
}

// loadBinaryFile is rustc's `load_binary_file` without the path
// suggestions.
func (cx *ExtCtxt) loadBinaryFile(originalPath string, macroSpan base.Span) ([]byte, base.Span, error) {
	resolved, err := cx.Host.ResolvePath(originalPath, macroSpan)
	if err != nil {
		return nil, base.Span{}, errorf(macroSpan, "%s", err.Error())
	}
	b, bsp, err := cx.Host.LoadBinaryFile(resolved)
	if err != nil {
		return nil, base.Span{}, errorf(macroSpan, "couldn't read `%s`: %v", resolved, err)
	}
	return b, bsp, nil
}
