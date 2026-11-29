package mirbuild

import (
	"regexp"
	"slices"
	"strings"
	"sync"

	"cmd/compile/internal/rust/mir"
)

// normRegexps are the patterns of the normalizers, compiled on first use
// so that the compiler binary pays nothing at start-up.
type normRegexps struct {
	// borrowckOnlyStmt matches the statements of rustc's built MIR that
	// only feed borrowck (or coverage) and that gorustc never emits.
	borrowckOnlyStmt *regexp.Regexp
	falseEdge        *regexp.Regexp
	falseUnwind      *regexp.Regexp
	userTypeOfLocal  *regexp.Regexp
	// pathPrefix matches a path qualifier `ident::` followed by a path
	// segment (not by `<`, which starts turbofish arguments).
	pathPrefix *regexp.Regexp
}

var (
	normREOnce sync.Once
	normREVal  *normRegexps
)

func normRE() *normRegexps {
	normREOnce.Do(initNormRE)
	return normREVal
}

func initNormRE() {
	normREVal = &normRegexps{
		borrowckOnlyStmt: regexp.MustCompile(`^(FakeRead|PlaceMention|AscribeUserType|Retag|BackwardIncompatibleDropHint)\(|^coverage |^_[0-9]+ = &fake `),
		falseEdge:        regexp.MustCompile(`falseEdge -> \[real: (bb[0-9]+), imaginary: bb[0-9]+\];`),
		falseUnwind:      regexp.MustCompile(`falseUnwind -> \[real: (bb[0-9]+), unwind[^\]]*\];`),
		userTypeOfLocal:  regexp.MustCompile(` as UserTypeProjection \{.*\};$`),
		pathPrefix:       regexp.MustCompile(`\b[A-Za-z_][A-Za-z0-9_]*::([A-Za-z_{])`),
	}
}

// NormalizeRustcBuilt turns a rustc `-Zdump-mir=built` dump into the text
// gorustc's built MIR prints as, normalized with NormalizeBuilt:
// borrowck-only statements (FakeRead, PlaceMention, AscribeUserType,
// Retag, coverage, BackwardIncompatibleDropHint and fake borrows) are
// deleted, FalseEdge and FalseUnwind terminators become a goto to their
// real target, and `//` comments, the `| User Type Annotations` section and
// the user type projections of local declarations (`let _3: i32 as
// UserTypeProjection { .. };`) are dropped. Locals that only fed fake
// borrows keep their declarations: gorustc allocates them too, so local
// numbering matches.
func NormalizeRustcBuilt(s string) string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "//") || strings.HasPrefix(t, "|") || normRE().borrowckOnlyStmt.MatchString(t) {
			continue
		}
		line = normRE().userTypeOfLocal.ReplaceAllString(line, ";")
		line = normRE().falseEdge.ReplaceAllString(line, "goto -> $1;")
		line = normRE().falseUnwind.ReplaceAllString(line, "goto -> $1;")
		out = append(out, line)
	}
	return NormalizeBuilt(strings.Join(out, "\n"))
}

// NormalizeBuilt normalizes gorustc's printed built MIR for comparison
// with NormalizeRustcBuilt output: closure and coroutine types lose their
// location (`{closure@a.rs:3:5: 3:7}` and gorustc's def-path form
// `{closure@a::f::{closure#0}}` both become `{closure}`), then
// path qualifiers are dropped (`core::option::Option` and
// `std::option::Option` both become `Option`: the unit-test environment has
// no std re-exports and no trimmed-path map, so printed paths differ from
// rustc's), then mir.NormalizeForDiff applies.
func NormalizeBuilt(s string) string {
	s = stripClosureNames(s)
	for {
		t := normRE().pathPrefix.ReplaceAllString(s, "$1")
		if t == s {
			break
		}
		s = t
	}
	return mir.NormalizeForDiff(s)
}

// stripClosureNames rewrites every `{closure@...}` / `{coroutine@...}`,
// with balanced braces inside, to `{closure}` / `{coroutine}`.
func stripClosureNames(s string) string {
	if !strings.Contains(s, "{closure@") && !strings.Contains(s, "{coroutine@") {
		return s
	}
	var b strings.Builder
	for {
		i := strings.Index(s, "{closure@")
		j := strings.Index(s, "{coroutine@")
		if i < 0 || (j >= 0 && j < i) {
			i = j
		}
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		at := i + strings.IndexByte(s[i:], '@')
		b.WriteString(s[:at])
		b.WriteByte('}')
		depth := 1
		k := at + 1
		for ; k < len(s) && depth > 0; k++ {
			switch s[k] {
			case '{':
				depth++
			case '}':
				depth--
			}
		}
		s = s[k:]
	}
}

// DiffBuilt compares gorustc's printed built MIR (ours) with a rustc
// `-Zdump-mir=built` dump (rustc), after normalizing ours with
// NormalizeBuilt and rustc's with NormalizeRustcBuilt. It returns ""
// if they are equal and otherwise a line diff: lines only in ours are
// prefixed with "-", lines only in rustc's with "+", common lines with
// " ". Inputs that are already normalized are unchanged by normalizing
// again, so goldens may be passed as is.
func DiffBuilt(ours, rustc string) string {
	a := strings.Split(strings.TrimSuffix(NormalizeBuilt(ours), "\n"), "\n")
	b := strings.Split(strings.TrimSuffix(NormalizeRustcBuilt(rustc), "\n"), "\n")
	if slices.Equal(a, b) {
		return ""
	}
	return lineDiff(a, b)
}

// LineDiff returns a line diff of a and b in DiffBuilt's format without
// normalizing them ("" if they are equal).
func LineDiff(a, b string) string {
	if a == b {
		return ""
	}
	return lineDiff(strings.Split(strings.TrimSuffix(a, "\n"), "\n"), strings.Split(strings.TrimSuffix(b, "\n"), "\n"))
}

// lineDiff renders a longest-common-subsequence line diff of a and b.
// MIR dumps are small, so the quadratic table is fine.
func lineDiff(a, b []string) string {
	n, m := len(a), len(b)
	lcs := make([][]int32, n+1)
	for i := range lcs {
		lcs[i] = make([]int32, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var sb strings.Builder
	i, j := 0, 0
	for i < n || j < m {
		switch {
		case i < n && j < m && a[i] == b[j]:
			sb.WriteString("  " + a[i] + "\n")
			i++
			j++
		case j < m && (i == n || lcs[i][j+1] >= lcs[i+1][j]):
			sb.WriteString("+ " + b[j] + "\n")
			j++
		default:
			sb.WriteString("- " + a[i] + "\n")
			i++
		}
	}
	return sb.String()
}

// BuiltScopeTree extracts the declaration section of a printed body
// (gorustc's PrintBody output or a raw rustc dump): the `scope N {`, `let`,
// `debug` and closing-brace lines between the signature and the first
// block, re-indented by nesting, with path qualifiers, closure and
// coroutine names and user type projections normalized as for DiffBuilt.
// Unlike NormalizeForDiff it keeps the order and nesting of the source
// scopes, which lint-level attributes and bindings determine.
func BuiltScopeTree(body string) string {
	var out []string
	depth := 0
	in := false
	for _, line := range strings.Split(body, "\n") {
		l := strings.TrimSpace(line)
		switch {
		case l == "" || strings.HasPrefix(l, "//"):
			continue
		case !in:
			in = strings.HasPrefix(l, "fn ")
			continue
		case strings.HasPrefix(l, "yields ") || l == "{":
			continue
		case strings.HasPrefix(l, "bb") && strings.HasSuffix(l, "{"):
			return strings.Join(out, "\n") + "\n"
		case l == "}":
			depth--
		}
		l = normRE().userTypeOfLocal.ReplaceAllString(l, ";")
		l = normRE().pathPrefix.ReplaceAllString(stripClosureNames(l), "$1")
		out = append(out, strings.Repeat("    ", max(depth, 0))+l)
		if strings.HasPrefix(l, "scope ") {
			depth++
		}
	}
	return strings.Join(out, "\n") + "\n"
}
