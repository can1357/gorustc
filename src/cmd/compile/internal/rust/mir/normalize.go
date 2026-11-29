package mir

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// normRegexps are the patterns of NormalizeForDiff, compiled on first use
// so that package initialization allocates nothing.
var normRegexps struct {
	once                      sync.Once
	closure, alloc, blockLine *regexp.Regexp
}

func normPatterns() (closure, alloc, blockLine *regexp.Regexp) {
	r := &normRegexps
	r.once.Do(func() {
		r.closure = regexp.MustCompile(`\{(closure|coroutine)@[^}]*\}`)
		r.alloc = regexp.MustCompile(`\balloc[0-9]+\b`)
		r.blockLine = regexp.MustCompile(`^bb[0-9]+( \(cleanup\))?: \{$`)
	})
	return r.closure, r.alloc, r.blockLine
}

// NormalizeForDiff canonicalizes MIR text (ours from [PrintBody] or real
// rustc's `--emit=mir` / `-Zdump-mir` output) so that the two can be
// compared statement by statement. It applies, to both sides alike:
//
//   - `//` comment lines and blank lines are dropped, and every line is
//     trimmed;
//   - `{closure@...}` and `{coroutine@...}` lose their span;
//   - allocation ids are renumbered in order of first appearance;
//   - in each body's declaration section (between the signature and the
//     first block) `scope N {` and the closing braces are dropped and the
//     `let`/`debug` lines are sorted, so scope nesting does not matter.
//
// Block labels, statements and terminators are kept verbatim after these
// substitutions.
func NormalizeForDiff(s string) string {
	normClosure, normAlloc, normBlockLine := normPatterns()
	var out []string
	var decls []string
	inDecls := false
	flushDecls := func() {
		slices.Sort(decls)
		out = append(out, decls...)
		decls = decls[:0]
	}
	allocs := map[string]string{}
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		line = normClosure.ReplaceAllString(line, "{$1}")
		line = normAlloc.ReplaceAllStringFunc(line, func(a string) string {
			if n, ok := allocs[a]; ok {
				return n
			}
			n := "alloc" + strconv.Itoa(len(allocs)+1)
			allocs[a] = n
			return n
		})
		switch {
		case inDecls && normBlockLine.MatchString(line):
			inDecls = false
			flushDecls()
			out = append(out, line)
		case inDecls:
			if strings.HasPrefix(line, "let ") || strings.HasPrefix(line, "debug ") || strings.HasPrefix(line, "coroutine debug ") {
				decls = append(decls, line)
			} else if !strings.HasPrefix(line, "scope ") && line != "}" {
				out = append(out, line)
			}
		case line == "{" || strings.HasSuffix(line, "{") && (strings.HasPrefix(line, "fn ") || strings.HasPrefix(line, "const ") || strings.HasPrefix(line, "static ")):
			inDecls = true
			out = append(out, line)
		default:
			out = append(out, line)
		}
	}
	if inDecls {
		flushDecls()
	}
	return strings.Join(out, "\n") + "\n"
}
