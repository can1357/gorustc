package syntax

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"cmd/compile/internal/rust/base"
)

// This file ports the comment handling of rustc_ast_pretty::pprust::state
// (`Comments`, `gather_comments`, `PrintState::print_comment` and friends)
// and the convenience methods of rustc_ast_pretty::pp. `-Zunpretty=normal`
// re-reads the source file and interleaves its non-doc comments with the
// printed AST by position.

// CommentStyle says where a comment sits relative to code.
type CommentStyle uint8

const (
	// CommentIsolated is a comment alone on its line(s).
	CommentIsolated CommentStyle = iota
	// CommentTrailing is a comment after code on the same line.
	CommentTrailing
	// CommentMixed is a block comment with code after it on the same line.
	CommentMixed
	// CommentBlankLine is an empty line (it carries no text).
	CommentBlankLine
)

// Comment is one gathered comment (or blank line) and its global position.
type Comment struct {
	Style CommentStyle
	Lines []string
	Pos   base.Pos
}

// Comments is the queue of a file's comments consumed while printing.
type Comments struct {
	sm         *base.SourceMap
	list       []Comment
	next       int
	start, end base.Pos // range of the comment file
}

// NewComments gathers the comments of f.
func NewComments(sm *base.SourceMap, f *base.SourceFile) *Comments {
	return &Comments{sm: sm, list: GatherComments(f), start: f.Start, end: f.End()}
}

// norm maps a position for comparison with comment positions. rustc's
// root file is the first file of its source map, so every position of
// another file (macro bodies from std, module files) compares greater than
// all comment positions; the dummy position compares smaller.
func (c *Comments) norm(p base.Pos) base.Pos {
	if p != 0 && (p < c.start || p > c.end) {
		return ^base.Pos(0)
	}
	return p
}

func (c *Comments) peek() *Comment {
	if c.next < len(c.list) {
		return &c.list[c.next]
	}
	return nil
}

func (c *Comments) pop() Comment {
	cm := c.list[c.next]
	c.next++
	return cm
}

func (c *Comments) line(p base.Pos) (*base.SourceFile, int) {
	f := c.sm.File(p)
	if f == nil {
		// rustc's first file starts at position 0, so dummy positions
		// fall on its first line.
		if len(c.list) > 0 {
			return c.sm.File(c.list[0].Pos), 1
		}
		return nil, 1
	}
	l, _ := f.LineCol(p)
	return f, l
}

// trailingComment pops the next comment if it is a trailing comment on the
// line where span ends, before nextPos (0 = not given).
func (c *Comments) trailingComment(span base.Span, nextPos base.Pos, hasNext bool) (Comment, bool) {
	cm := c.peek()
	if cm == nil || cm.Style != CommentTrailing {
		return Comment{}, false
	}
	next := cm.Pos + 1
	if hasNext {
		next = c.norm(nextPos)
	}
	if c.norm(span.Hi) < cm.Pos && cm.Pos < next {
		f1, l1 := c.line(span.Hi)
		f2, l2 := c.line(cm.Pos)
		if f1 == f2 && l1 == l2 {
			return c.pop(), true
		}
	}
	return Comment{}, false
}

// GatherComments is rustc's `gather_comments`: the shebang, non-doc
// comments, frontmatter and blank lines of f in source order.
func GatherComments(f *base.SourceFile) []Comment {
	text := string(f.Src)
	start := f.Start
	pos := 0
	var comments []Comment
	codeToTheLeft := false

	if n, ok := stripShebang(text); ok {
		comments = append(comments, Comment{Style: CommentIsolated, Lines: []string{text[:n]}, Pos: start})
		pos += n
	}

	c := cursor{src: text[pos:], frontmatterAllowed: true}
	base0 := pos
	for {
		t := c.advanceToken()
		if t.kind == rawEOF {
			break
		}
		tpos := base0 + t.start
		tend := base0 + t.end
		tokText := text[tpos:tend]
		switch t.kind {
		case rawWhitespace:
			if idx := strings.IndexByte(tokText, '\n'); idx >= 0 {
				codeToTheLeft = false
				for {
					nx := strings.IndexByte(tokText[idx+1:], '\n')
					if nx < 0 {
						break
					}
					idx += 1 + nx
					comments = append(comments, Comment{Style: CommentBlankLine, Pos: start + base.Pos(tpos+idx)})
				}
			}
		case rawBlockComment:
			if t.docStyle == docNone {
				codeToTheRight := !(tend < len(text) && (text[tend] == '\r' || text[tend] == '\n'))
				var style CommentStyle
				switch {
				case codeToTheRight:
					style = CommentMixed
				case !codeToTheLeft:
					style = CommentIsolated
				default:
					style = CommentTrailing
				}
				lineBegin := strings.LastIndexByte(text[:tpos], '\n') + 1
				col := utf8.RuneCountInString(text[lineBegin:tpos])
				comments = append(comments, Comment{Style: style, Lines: splitBlockCommentIntoLines(tokText, col),
					Pos: start + base.Pos(tpos)})
			}
		case rawLineComment:
			if t.docStyle == docNone {
				style := CommentIsolated
				if codeToTheLeft {
					style = CommentTrailing
				}
				comments = append(comments, Comment{Style: style, Lines: []string{strings.TrimSuffix(tokText, "\r")}, Pos: start + base.Pos(tpos)})
			}
		case rawFrontmatter:
			codeToTheLeft = false
			comments = append(comments, Comment{Style: CommentIsolated, Lines: []string{tokText}, Pos: start + base.Pos(tpos)})
		default:
			codeToTheLeft = true
		}
	}
	return comments
}

// rustLines splits s as Rust's `str::lines`.
func rustLines(s string) []string {
	var out []string
	for len(s) > 0 {
		i := strings.IndexByte(s, '\n')
		var l string
		if i < 0 {
			l, s = s, ""
		} else {
			l, s = s[:i], s[i+1:]
			l = strings.TrimSuffix(l, "\r")
		}
		out = append(out, l)
	}
	return out
}

func splitBlockCommentIntoLines(text string, col int) []string {
	lines := rustLines(text)
	for i := 1; i < len(lines); i++ {
		lines[i] = trimWhitespacePrefix(lines[i], col)
	}
	return lines
}

func trimWhitespacePrefix(s string, col int) string {
	idx := 0
	n := 0
	for i, ch := range s {
		if n == col {
			break
		}
		n++
		if !unicode.IsSpace(ch) {
			return s
		}
		idx = i + utf8.RuneLen(ch)
	}
	if idx < len(s) {
		return s[idx:]
	}
	return ""
}

// pp convenience methods (pp/convenience in rustc).

func (p *ppPrinter) rbox(indent int, b ppBreaks) ppBox {
	return p.scanBegin(ppToken{kind: ppBegin, beginOffset: indent, breaks: b})
}

func (p *ppPrinter) visualAlign() ppBox {
	return p.scanBegin(ppToken{kind: ppBegin, visual: true, breaks: ppConsistent})
}

func (p *ppPrinter) wordSpace(w string) {
	p.word(w)
	p.spaceBreak()
}

func (p *ppPrinter) nbsp() { p.word(" ") }

func (p *ppPrinter) wordNbsp(w string) {
	p.word(w)
	p.nbsp()
}

func (p *ppPrinter) zerobreak() { p.breakOffset(0, 0) }

func (p *ppPrinter) popen()  { p.word("(") }
func (p *ppPrinter) pclose() { p.word(")") }

func (p *ppPrinter) hardbreakIfNotBOL() {
	if !p.isBeginningOfLine() {
		p.hardbreak()
	}
}

func (p *ppPrinter) spaceIfNotBOL() {
	if !p.isBeginningOfLine() {
		p.spaceBreak()
	}
}

func (p *ppPrinter) trailingComma() {
	p.scanBreak(ppToken{kind: ppBreak, preBreak: ','})
}

func (p *ppPrinter) trailingCommaOrSpace() {
	p.scanBreak(ppToken{kind: ppBreak, blankSpace: 1, preBreak: ','})
}

// offset adds to the offset of the last buffered token if it is a break.
func (p *ppPrinter) offset(off int) {
	if !p.buf.isEmpty() {
		if last := &p.buf.last().tok; last.kind == ppBreak {
			last.offset += off
		}
	}
}

// Comment printing (PrintState).

func (st *tokenPrinter) maybePrintComment(pos base.Pos) bool {
	if st.comments == nil {
		return false
	}
	has := false
	pos = st.comments.norm(pos)
	for {
		cm := st.comments.peek()
		if cm == nil || cm.Pos >= pos {
			break
		}
		has = true
		st.printComment(st.comments.pop())
	}
	return has
}

func (st *tokenPrinter) printComment(cm Comment) {
	p := &st.p
	switch cm.Style {
	case CommentMixed:
		if !p.isBeginningOfLine() {
			p.zerobreak()
		}
		if n := len(cm.Lines); n > 0 {
			ib := p.ibox(0)
			for _, l := range cm.Lines[:n-1] {
				p.word(l)
				p.hardbreak()
			}
			p.word(cm.Lines[n-1])
			p.spaceBreak()
			p.end(ib)
		}
		p.zerobreak()
	case CommentIsolated:
		p.hardbreakIfNotBOL()
		for _, l := range cm.Lines {
			if l != "" {
				p.word(l)
			}
			p.hardbreak()
		}
	case CommentTrailing:
		if !p.isBeginningOfLine() {
			p.word(" ")
		}
		if len(cm.Lines) == 1 {
			p.word(cm.Lines[0])
			p.hardbreak()
		} else {
			vb := p.visualAlign()
			for _, l := range cm.Lines {
				if l != "" {
					p.word(l)
				}
				p.hardbreak()
			}
			p.end(vb)
		}
	case CommentBlankLine:
		twice := false
		if t, ok := p.lastToken(); ok {
			switch t.kind {
			case ppString:
				twice = t.str == ";"
			case ppBegin, ppEnd:
				twice = true
			}
		}
		if twice {
			p.hardbreak()
		}
		p.hardbreak()
	}
}

func (st *tokenPrinter) maybePrintTrailingComment(span base.Span, nextPos base.Pos, hasNext bool) {
	if st.comments == nil {
		return
	}
	if cm, ok := st.comments.trailingComment(span, nextPos, hasNext); ok {
		st.printComment(cm)
	}
}

func (st *tokenPrinter) printRemainingComments() {
	if st.comments == nil || st.comments.peek() == nil {
		st.p.hardbreak()
	}
	if st.comments == nil {
		return
	}
	for st.comments.peek() != nil {
		st.printComment(st.comments.pop())
	}
}

func (st *tokenPrinter) maybePrintShebang() {
	if st.comments == nil {
		return
	}
	if cm := st.comments.peek(); cm != nil && cm.Style == CommentIsolated && len(cm.Lines) > 0 &&
		strings.HasPrefix(cm.Lines[0], "#!") {
		st.printComment(st.comments.pop())
	}
}
