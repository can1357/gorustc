package driver

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"cmd/compile/internal/rust/session"
)

var crateAttrREs = sync.OnceValue(func() (r struct{ name, typ *regexp.Regexp }) {
	r.name = regexp.MustCompile(`^#!\[\s*crate_name\s*=\s*"([^"\\]*)"\s*\]$`)
	r.typ = regexp.MustCompile(`^#!\[\s*crate_type\s*=\s*"([^"\\]*)"\s*\]$`)
	return
})

// applyCrateAttrs honours the root file's `#![crate_name = "..."]` and
// `#![crate_type = "..."]` attributes, which decide the crate name and the
// output files before the crate is parsed (rustc_interface's
// get_crate_name and collect_crate_types): the name must agree with
// --crate-name if both are given; the types apply when no --crate-type
// was given. Only the leading inner attributes of the root file are read,
// as literal attributes (not through cfg_attr or macros).
func (inv *Invocation) applyCrateAttrs(wd string) error {
	if inv.Input == "" || inv.Input == "-" {
		return nil
	}
	p := inv.Input
	if !filepath.IsAbs(p) {
		p = filepath.Join(wd, p)
	}
	src, err := os.ReadFile(p)
	if err != nil {
		return nil // reported when the crate is compiled
	}
	res := crateAttrREs()
	var attrTypes []session.CrateType
	var attrTypeNames []string
	for _, a := range leadingInnerAttrs(src) {
		if m := res.name.FindStringSubmatch(a); m != nil {
			if inv.CrateName != "" && inv.CrateName != m[1] {
				return usagef("`--crate-name` and `#[crate_name]` are required to match, but `%s` != `%s`", inv.CrateName, m[1])
			}
			inv.CrateName = m[1]
		} else if m := res.typ.FindStringSubmatch(a); m != nil {
			ct, ok := parseCrateType(m[1])
			if !ok {
				return usagef("invalid `crate_type` value")
			}
			attrTypes = append(attrTypes, ct)
			attrTypeNames = append(attrTypeNames, m[1])
		}
	}
	if inv.crateTypesDefaulted && len(attrTypes) > 0 {
		inv.CrateTypes, inv.crateTypeNames = nil, nil
		for i, ct := range attrTypes {
			if !containsCrateType(inv.CrateTypes, ct) {
				inv.CrateTypes = append(inv.CrateTypes, ct)
				inv.crateTypeNames = append(inv.crateTypeNames, attrTypeNames[i])
			}
		}
		inv.crateTypesDefaulted = false
	}
	return nil
}

func containsCrateType(ts []session.CrateType, t session.CrateType) bool {
	for _, x := range ts {
		if x == t {
			return true
		}
	}
	return false
}

// leadingInnerAttrs returns the text of the inner attributes (`#![...]`)
// at the start of a Rust source file, after an optional BOM and shebang,
// skipping whitespace and comments, with internal whitespace kept.
func leadingInnerAttrs(src []byte) []string {
	s := string(src)
	s = strings.TrimPrefix(s, "\uFEFF")
	if strings.HasPrefix(s, "#!") && !strings.HasPrefix(strings.TrimLeft(s[2:], " \t"), "[") {
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			s = s[i+1:]
		} else {
			return nil
		}
	}
	var out []string
	for {
		s = skipTrivia(s)
		if !strings.HasPrefix(s, "#!") {
			return out
		}
		rest := skipTrivia(s[2:])
		if !strings.HasPrefix(rest, "[") {
			return out
		}
		end := attrEnd(rest)
		if end < 0 {
			return out
		}
		body := rest[1:end]
		out = append(out, "#!["+body+"]")
		s = rest[end+1:]
	}
}

// skipTrivia skips whitespace, line comments and (nested) block comments.
// Doc comments (`//!`, `/*!`) are trivia here: they are inner attributes,
// but never crate_name or crate_type.
func skipTrivia(s string) string {
	for {
		s = strings.TrimLeft(s, " \t\r\n")
		switch {
		case strings.HasPrefix(s, "//"):
			i := strings.IndexByte(s, '\n')
			if i < 0 {
				return ""
			}
			s = s[i+1:]
		case strings.HasPrefix(s, "/*"):
			depth, i := 1, 2
			for i < len(s) && depth > 0 {
				switch {
				case strings.HasPrefix(s[i:], "/*"):
					depth++
					i += 2
				case strings.HasPrefix(s[i:], "*/"):
					depth--
					i += 2
				default:
					i++
				}
			}
			s = s[i:]
		default:
			return s
		}
	}
}

// attrEnd returns the index of the `]` closing the `[` at s[0], skipping
// nested brackets and string literals, or -1.
func attrEnd(s string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				return i
			}
		case '"':
			for i++; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' {
					i++
				}
			}
		}
	}
	return -1
}
