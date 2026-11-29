// Package base holds the identifiers shared by every stage of the Rust
// frontend: crate and definition ids, source positions, spans, hygiene
// contexts and identifiers.
//
// It has no dependencies on other frontend packages; every other package may
// import it. Keep it free of logic that belongs to a stage.
package base

import "fmt"

// CrateNum indexes a crate in the whole-program crate graph. The graph is
// loaded in one process, so there is no distinguished "local" crate.
type CrateNum uint32

// DefIndex indexes a definition inside its crate's definition table.
type DefIndex uint32

// DefId names one definition (item, field, variant, generic parameter,
// closure, ...) program-wide.
type DefId struct {
	Krate CrateNum
	Index DefIndex
}

// InvalidDefIndex marks the absence of a definition.
const InvalidDefIndex DefIndex = ^DefIndex(0)

// NoDef is the DefId used where no definition applies.
var NoDef = DefId{Krate: ^CrateNum(0), Index: InvalidDefIndex}

// IsValid reports whether d names a definition.
func (d DefId) IsValid() bool { return d.Index != InvalidDefIndex }

func (d DefId) String() string {
	if !d.IsValid() {
		return "DefId(none)"
	}
	return fmt.Sprintf("DefId(%d:%d)", d.Krate, d.Index)
}

// Edition is a Rust language edition. Ordered, so `e >= Edition2021` works.
type Edition uint8

const (
	Edition2015 Edition = iota
	Edition2018
	Edition2021
	Edition2024
)

func (e Edition) String() string {
	switch e {
	case Edition2015:
		return "2015"
	case Edition2018:
		return "2018"
	case Edition2021:
		return "2021"
	case Edition2024:
		return "2024"
	}
	return "edition?"
}

// ParseEdition parses the value of rustc's --edition flag.
func ParseEdition(s string) (Edition, bool) {
	switch s {
	case "2015":
		return Edition2015, true
	case "2018":
		return Edition2018, true
	case "2021":
		return Edition2021, true
	case "2024":
		return Edition2024, true
	}
	return Edition2015, false
}

// Pos is a byte offset into the global source map (see [SourceMap]). Every
// loaded file occupies a disjoint range of positions.
type Pos uint32

// SyntaxCtxt is a hygiene context: an interned chain of macro expansion
// marks. The zero value is the root context (code not produced by a macro).
// Operations on contexts live in hygiene.go.
type SyntaxCtxt uint32

// RootCtxt is the hygiene context of code written directly in a source file.
const RootCtxt SyntaxCtxt = 0

// ExpnId identifies one macro expansion. The zero value is the root
// (no expansion).
type ExpnId uint32

// RootExpn is the pseudo-expansion that contains all source code.
const RootExpn ExpnId = 0

// Span is a half-open source range [Lo, Hi) plus the hygiene context of the
// tokens it covers. The zero Span is the dummy span.
type Span struct {
	Lo, Hi Pos
	Ctxt   SyntaxCtxt
}

// IsDummy reports whether s carries no position.
func (s Span) IsDummy() bool { return s.Lo == 0 && s.Hi == 0 }

// To returns a span enclosing both s and end, as rustc's `Span::to`: the
// operands may come in either order (macros can re-emit tokens out of source
// order). Spans with different hygiene contexts are not combined: the result
// is then whichever operand is not in the root context (s if neither is).
// A dummy operand yields the other operand.
func (s Span) To(end Span) Span {
	if s.IsDummy() {
		return end
	}
	if end.IsDummy() {
		return s
	}
	if s.Ctxt != end.Ctxt {
		if s.Ctxt == RootCtxt {
			return end
		}
		return s
	}
	return Span{Lo: min(s.Lo, end.Lo), Hi: max(s.Hi, end.Hi), Ctxt: s.Ctxt}
}

// WithCtxt returns s with its hygiene context replaced.
func (s Span) WithCtxt(c SyntaxCtxt) Span { s.Ctxt = c; return s }

// Ident is an identifier together with where it was written. Two local
// variable identifiers refer to the same binding only if both the name and
// the (normalized) hygiene context of the span match.
type Ident struct {
	Name string
	Span Span
}

func (i Ident) String() string { return i.Name }
