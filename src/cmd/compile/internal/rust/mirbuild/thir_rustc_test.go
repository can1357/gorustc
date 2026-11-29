package mirbuild_test

import (
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"cmd/compile/internal/rust/mirbuild"
	"cmd/compile/internal/rust/thir"
)

// TestDSLThirMatchesRustc checks the DSL bodies of the golden tests
// against real rustc: the THIR the DSL builds, printed by thir.Print, must
// match `rustc -Zunpretty=thir-tree` for every golden body, up to what
// differs by construction (spans, HIR ids and scope numbers, fields
// gorustc's THIR omits, and printer formatting of types, constants and
// patterns). This catches wrong types, missing adjustments and wrong
// pattern shapes in the DSL before MIR building runs. It needs the pinned
// rustc and does not run with -short.
func TestDSLThirMatchesRustc(t *testing.T) {
	rustc := rustcPath()
	if rustc == "" || testing.Short() {
		t.Skip("needs the pinned nightly rustc")
	}
	for _, src := range readSources(t) {
		t.Run(src.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join("testdata", "src", src.name+".rs")
			out, err := exec.Command(rustc, "--edition", "2024", "--crate-type", "lib", "--crate-name", src.name, "-Zunpretty=thir-tree", path).Output()
			if err != nil {
				t.Fatalf("rustc -Zunpretty=thir-tree %s: %v", path, err)
			}
			want := splitThirTree(string(out))
			e := newEnv(t, src.name, src.overflowChecks())
			defs := goldenCases[src.name](e)
			for _, fn := range src.goldens {
				w, ok := want[fn]
				if !ok {
					t.Fatalf("rustc printed no THIR for %s", fn)
				}
				b := e.thirs[defs[fn]]
				got := normalizeThirTree(thir.Print(b.Thir, b.Expr, thir.PrintConfig{Env: e.tcx}))
				w = normalizeThirTree(w)
				if got != w {
					t.Errorf("%s: DSL THIR differs from rustc's (- DSL, + rustc):\n%s", fn, lineDiffText(got, w))
				}
			}
		})
	}
}

var thirTreeHeader = regexp.MustCompile(`^DefId\([0-9]+:[0-9]+ ~ [^:]+::(.*)\):$`)

// splitThirTree splits rustc's thir-tree output into bodies keyed by rustc
// dump name (`f`, `f-{closure#0}`).
func splitThirTree(s string) map[string]string {
	out := map[string]string{}
	var cur string
	var b strings.Builder
	flush := func() {
		if cur != "" {
			out[cur] = b.String()
		}
		b.Reset()
	}
	for _, line := range strings.Split(s, "\n") {
		if m := thirTreeHeader.FindStringSubmatch(line); m != nil {
			flush()
			cur = strings.ReplaceAll(m[1], "::{", "-{")
			continue
		}
		b.WriteString(line + "\n")
	}
	flush()
	return out
}

var (
	thirDropField  = regexp.MustCompile(`^(span|fn_span|ty_span|safety_mode|lint_level|user_ty|user_ty_span|fake_reads|is_shorthand|movability|args|closure_id|variants|flags|repr|extra|expanded_const|ascriptions):`)
	thirPathPrefix = regexp.MustCompile(`\b[A-Za-z_][A-Za-z0-9_]*(\[[0-9a-f]+\])?::`)
	thirDefId      = regexp.MustCompile(`DefId\([^)]*\)`)
	// HIR local ids, in HirIds and scopes; renumbered by first appearance.
	thirLocalId   = regexp.MustCompile(`(HirId\([^)]*\.|temp_scope_id: |block: |(?:Node|IfThen|IfThen\[edition2024\]|MatchGuard|Destruction|CallSite|Arguments)\()([0-9]+)`)
	thirLiteral   = regexp.MustCompile(`Literal\( lit: (.*), neg: (\w+)\)`)
	thirLitValue  = regexp.MustCompile(`node: (?:Int\(Pu128\((\d+)\)|Bool\((\w+)\))`)
	thirIntSuffix = regexp.MustCompile(`\b(\d+)_[iu](8|16|32|64|128|size)\b`)
	thirAssignOp  = regexp.MustCompile(`op: (\w+)Assign$`)
	thirNumeric   = regexp.MustCompile(`^(\d+|true|false)$`)
)

// normalizeThirTree reduces a thir-tree dump (rustc's or thir.Print's) to
// what both print alike. HIR local ids are renumbered in order of first
// appearance, so that scopes, labels and variables must refer to the same
// nodes on both sides.
func normalizeThirTree(s string) string {
	lines := strings.Split(s, "\n")
	var out []string
	ids := map[string]string{}
	indent := func(l string) int { return len(l) - len(strings.TrimLeft(l, " ")) }
	for i := 0; i < len(lines); i++ {
		l := strings.TrimRight(lines[i], " ")
		tl := strings.TrimSpace(l)
		if tl == "" {
			continue
		}
		// Multi-line fields one printer spells on one line: the pattern of
		// a `let` expression, and pattern extras.
		if tl == "pat:" || strings.HasPrefix(tl, "extra: PatExtra {") {
			in := indent(l)
			for i+1 < len(lines) && (strings.TrimSpace(lines[i+1]) == "" || indent(lines[i+1]) > in) {
				i++
			}
			if tl != "pat:" && i+1 < len(lines) && strings.TrimSpace(lines[i+1]) == "}" && indent(lines[i+1]) == in {
				i++
			}
			if tl == "pat:" {
				out = append(out, strings.Repeat(" ", in)+"pat <printer>")
			}
			continue
		}
		if strings.HasPrefix(tl, "pat: Pat {") {
			out = append(out, l[:indent(l)]+"pat <printer>")
			continue
		}
		if thirDropField.MatchString(tl) {
			continue
		}
		l = thirPathPrefix.ReplaceAllString(l, "")
		l = thirDefId.ReplaceAllString(l, "DefId")
		l = thirLocalId.ReplaceAllStringFunc(l, func(m string) string {
			sm := thirLocalId.FindStringSubmatch(m)
			prefix := sm[1]
			if strings.HasPrefix(prefix, "HirId(") {
				prefix = "HirId(."
			}
			id, ok := ids[sm[2]]
			if !ok {
				id = "#" + strconv.Itoa(len(ids))
				ids[sm[2]] = id
			}
			return prefix + id
		})
		l = strings.ReplaceAll(l, "&'{erased} ", "&")
		l = strings.ReplaceAll(l, "ZstLiteral(user_ty: None)", "ZstLiteral")
		l = thirAssignOp.ReplaceAllString(l, "op: $1")
		l = thirIntSuffix.ReplaceAllString(l, "$1")
		tl = strings.TrimSpace(l)
		pre := l[:indent(l)]
		switch {
		case strings.HasPrefix(tl, "value: "), strings.HasPrefix(tl, "Range ( PatRange"):
			// Constants and range patterns are printed differently.
			l = pre + strings.Fields(tl)[0] + " <printer>"
		case strings.HasPrefix(tl, "NamedConst {"):
			l = pre + "NamedConst"
		case strings.HasPrefix(tl, "ty: ") && (strings.Contains(tl, "FnDef") || strings.Contains(tl, "fn(") ||
			strings.Contains(tl, "losure") || strings.Contains(tl, "oroutine")):
			l = pre + "ty: <fn/closure>"
		}
		if m := thirLiteral.FindStringSubmatchIndex(l); m != nil {
			v := l[m[2]:m[3]]
			if vm := thirLitValue.FindStringSubmatch(v); vm != nil {
				v = vm[1] + vm[2]
			}
			if !thirNumeric.MatchString(v) {
				v = "?"
			}
			l = l[:m[0]] + "Literal(" + v + ", neg: " + l[m[4]:m[5]] + ")"
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n") + "\n"
}

// lineDiffText shows the changed lines of mirbuild.LineDiff(a, b) with a
// little context.
func lineDiffText(a, b string) string {
	d := strings.Split(mirbuild.LineDiff(a, b), "\n")
	var out []string
	last := -1
	for i, l := range d {
		if !strings.HasPrefix(l, "- ") && !strings.HasPrefix(l, "+ ") {
			continue
		}
		for j := max(i-3, last+1); j < i; j++ {
			out = append(out, d[j])
		}
		out = append(out, l)
		last = i
	}
	return strings.Join(out, "\n")
}
