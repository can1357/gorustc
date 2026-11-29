package syntax

import (
	"cmd/compile/internal/rust/base"
)

// This file ports rustc_ast::format: the parsed form of `format_args!`.

// FormatArgs is a parsed `format_args!` invocation. Span is the format
// string literal's span.
type FormatArgs struct {
	Span      base.Span
	Template  []FormatArgsPiece
	Arguments FormatArguments
	// UncookedFmtStr is the raw format string literal (kind and symbol).
	UncookedFmtStr Lit
	// IsSourceLiteral says whether the format string was written as a
	// literal in the source (as opposed to coming from a macro).
	IsSourceLiteral bool
}

// FormatArgsPiece is a literal piece (Placeholder nil) or a placeholder.
type FormatArgsPiece struct {
	Literal     string
	Placeholder *FormatPlaceholder
}

// FormatArguments are the arguments of format_args!: explicit unnamed,
// explicit named, then implicitly captured ones.
type FormatArguments struct {
	arguments       []FormatArgument
	numUnnamedArgs  int
	numExplicitArgs int
	names           map[string]int
}

// Add appends an argument and returns its index. Captured arguments must
// be added after all explicit ones.
func (f *FormatArguments) Add(arg FormatArgument) int {
	index := len(f.arguments)
	if arg.Kind.Kind != FormatArgNormal {
		if f.names == nil {
			f.names = make(map[string]int)
		}
		f.names[arg.Kind.Ident.Name] = index
	} else if len(f.names) == 0 {
		f.numUnnamedArgs++
	}
	if arg.Kind.Kind != FormatArgCaptured {
		if f.numExplicitArgs != len(f.arguments) {
			base.Bugf("captured arguments must be added last")
		}
		f.numExplicitArgs++
	}
	f.arguments = append(f.arguments, arg)
	return index
}

// ByName returns the argument named name.
func (f *FormatArguments) ByName(name string) (int, *FormatArgument, bool) {
	i, ok := f.names[name]
	if !ok {
		return 0, nil, false
	}
	return i, &f.arguments[i], true
}

// ByIndex returns the i'th explicit argument.
func (f *FormatArguments) ByIndex(i int) (*FormatArgument, bool) {
	if i < f.numExplicitArgs {
		return &f.arguments[i], true
	}
	return nil, false
}

// UnnamedArgs returns the explicit unnamed arguments.
func (f *FormatArguments) UnnamedArgs() []FormatArgument { return f.arguments[:f.numUnnamedArgs] }

// NamedArgs returns the explicit named arguments.
func (f *FormatArguments) NamedArgs() []FormatArgument {
	return f.arguments[f.numUnnamedArgs:f.numExplicitArgs]
}

// ExplicitArgs returns all explicit arguments.
func (f *FormatArguments) ExplicitArgs() []FormatArgument { return f.arguments[:f.numExplicitArgs] }

// AllArgs returns all arguments; the elements may be modified in place.
func (f *FormatArguments) AllArgs() []FormatArgument { return f.arguments }

// FormatArgumentKindTag is the tag of a FormatArgumentKind.
type FormatArgumentKindTag uint8

const (
	FormatArgNormal   FormatArgumentKindTag = iota // `arg`
	FormatArgNamed                                 // `name = arg`
	FormatArgCaptured                              // `{name}` captured from scope
)

// FormatArgumentKind says how an argument was given; Ident is set for
// named and captured arguments.
type FormatArgumentKind struct {
	Kind  FormatArgumentKindTag
	Ident base.Ident
}

// FormatArgument is one argument of format_args!.
type FormatArgument struct {
	OriginalSpan base.Span
	Kind         FormatArgumentKind
	Expr         *Expr
}

// FormatPlaceholder is a `{...}` placeholder.
type FormatPlaceholder struct {
	Argument      FormatArgPosition
	Span          OptSpan
	FormatTrait   FormatTrait
	FormatOptions FormatOptions
}

// FormatArgPositionKind says how a position was written.
type FormatArgPositionKind uint8

const (
	FormatArgPosImplicit FormatArgPositionKind = iota // `{}` or `{:.*}`
	FormatArgPosNumber                                // `{1}`, `{:1$}`
	FormatArgPosNamed                                 // `{a}`, `{:a$}`
)

// FormatArgPosition refers to an argument. IndexOK is false when the
// argument does not exist (Index is then where it would have been).
type FormatArgPosition struct {
	Index   int
	IndexOK bool
	Kind    FormatArgPositionKind
	Span    OptSpan
}

// FormatTrait is the formatting trait of a placeholder.
type FormatTrait uint8

const (
	FormatDisplay  FormatTrait = iota // {}
	FormatDebug                       // {:?}
	FormatLowerExp                    // {:e}
	FormatUpperExp                    // {:E}
	FormatOctal                       // {:o}
	FormatPointer                     // {:p}
	FormatBinary                      // {:b}
	FormatLowerHex                    // {:x}
	FormatUpperHex                    // {:X}
)

// FormatSign is the optional `+`/`-` flag.
type FormatSign uint8

const (
	FormatSignNone FormatSign = iota
	FormatSignPlus
	FormatSignMinus
)

// FormatDebugHex is the optional `x`/`X` debug flag.
type FormatDebugHex uint8

const (
	FormatDebugHexNone FormatDebugHex = iota
	FormatDebugHexLower
	FormatDebugHexUpper
)

// FormatAlignment is the optional alignment.
type FormatAlignment uint8

const (
	FormatAlignNone FormatAlignment = iota
	FormatAlignLeft
	FormatAlignRight
	FormatAlignCenter
)

// FormatCount is a width or precision: a literal or an argument.
type FormatCount struct {
	IsArg   bool
	Literal uint16
	Arg     FormatArgPosition
}

// FormatOptions are the `:...` options of a placeholder.
type FormatOptions struct {
	Width     *FormatCount
	Precision *FormatCount
	Alignment FormatAlignment
	Fill      rune
	HasFill   bool
	Sign      FormatSign
	Alternate bool
	ZeroPad   bool
	DebugHex  FormatDebugHex
}
