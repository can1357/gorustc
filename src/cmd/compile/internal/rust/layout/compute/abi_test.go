package compute

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/ty"
)

// llvmScalar returns the LLVM immediate type of a scalar.
func llvmScalar(s layout.Scalar) string {
	if s.IsBool() {
		return "i1"
	}
	p := s.Value
	switch p.Kind {
	case layout.PrimInt:
		return fmt.Sprintf("i%d", p.Int.Size().Bits())
	case layout.PrimFloat:
		return [...]string{"half", "float", "double", "fp128"}[p.Float]
	}
	return "ptr"
}

func llvmReg(r layout.Reg) string {
	switch r.Kind {
	case layout.RegInteger:
		return fmt.Sprintf("i%d", r.Size.Bits())
	case layout.RegFloat:
		return map[uint64]string{2: "half", 4: "float", 8: "double", 16: "fp128"}[r.Size.Bytes()]
	}
	return fmt.Sprintf("<%d x i8>", r.Size.Bytes())
}

func llvmCast(c *layout.CastTarget) string {
	var parts []string
	for _, r := range c.Prefix {
		parts = append(parts, llvmReg(r))
	}
	u := c.Rest.Unit
	n := (c.Rest.Total.Bytes() + u.Size.Bytes() - 1) / u.Size.Bytes()
	rest := llvmReg(u)
	if c.Rest.Total.Bytes()%u.Size.Bytes() != 0 && u.Kind == layout.RegInteger && n == 1 {
		rest = fmt.Sprintf("i%d", c.Rest.Total.Bits())
	} else if n > 1 {
		rest = fmt.Sprintf("[%d x %s]", n, rest)
	}
	if len(parts) == 0 {
		return rest
	}
	return "{ " + strings.Join(append(parts, rest), ", ") + " }"
}

func extStr(a layout.ArgAttributes) string {
	switch a.ArgExt {
	case layout.ExtZext:
		return "zeroext"
	case layout.ExtSext:
		return "signext"
	}
	return ""
}

func join(xs ...string) string {
	var o []string
	for _, x := range xs {
		if x != "" {
			o = append(o, x)
		}
	}
	return strings.Join(o, " ")
}

// renderFnAbi renders an FnAbi as the normalized LLVM signature rustc
// would emit: "ret (param, param, ...)".
func renderFnAbi(fa *layout.FnAbi) string {
	var ps []string
	ret := "void"
	switch r := fa.Ret; r.Mode.Kind {
	case layout.PassDirect:
		ret = join(extStr(r.Mode.Attrs), llvmScalar(r.Layout.BackendRepr.A))
	case layout.PassPair:
		ret = fmt.Sprintf("{ %s, %s }", llvmScalar(r.Layout.BackendRepr.A), llvmScalar(r.Layout.BackendRepr.B))
	case layout.PassCast:
		ret = llvmCast(r.Mode.Cast)
	case layout.PassIndirect:
		ps = append(ps, fmt.Sprintf("ptr sret([%d x i8]) align %d", r.Layout.Size, r.Layout.Align.Bytes()))
	}
	for _, a := range fa.Args {
		switch a.Mode.Kind {
		case layout.PassDirect:
			ps = append(ps, join(llvmScalar(a.Layout.BackendRepr.A), extStr(a.Mode.Attrs)))
		case layout.PassPair:
			ps = append(ps, join(llvmScalar(a.Layout.BackendRepr.A), extStr(a.Mode.Attrs)),
				join(llvmScalar(a.Layout.BackendRepr.B), extStr(a.Mode.Attrs2)))
		case layout.PassCast:
			ps = append(ps, llvmCast(a.Mode.Cast))
		case layout.PassIndirect:
			if a.Mode.OnStack {
				ps = append(ps, fmt.Sprintf("ptr byval([%d x i8]) align %d", a.Layout.Size, a.Mode.Attrs.PointeeAlign.Bytes()))
			} else {
				ps = append(ps, "ptr")
			}
		case layout.PassIndirectUnsized:
			meta := "ptr"
			if k := a.Layout.Ty.Kind(); k == ty.Slice || k == ty.Str {
				meta = "i64"
			}
			ps = append(ps, "ptr", meta)
		}
	}
	cc := map[layout.CanonAbi]string{layout.CanonX86SysV64: "x86_64_sysvcc ", layout.CanonRustCold: "preserve_mostcc "}[fa.Conv]
	return cc + ret + " (" + strings.Join(ps, ", ") + ")"
}

var defineRE = regexp.MustCompile(`^define (.*?) @(\w+)\((.*)\) unnamed_addr`)

func splitTop(s string) []string {
	var out []string
	depth, start := 0, 0
	for i, c := range s {
		switch c {
		case '{', '[', '(', '<':
			depth++
		case '}', ']', ')', '>':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	if strings.TrimSpace(s[start:]) != "" {
		out = append(out, strings.TrimSpace(s[start:]))
	}
	return out
}

// normalizeLLVMParam keeps the type and the ABI-relevant attributes of an
// LLVM parameter (or return type).
func normalizeLLVMParam(p string) string {
	toks := splitSpaces(p)
	var typ string
	var attrs []string
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		switch {
		case strings.HasPrefix(t, "%"):
		case t == "zeroext" || t == "signext" || t == "inreg":
			attrs = append(attrs, t)
		case strings.HasPrefix(t, "byval(") || strings.HasPrefix(t, "sret("):
			attrs = append(attrs, t)
			if i+2 < len(toks)+1 && i+1 < len(toks) && toks[i+1] == "align" {
				attrs = append(attrs, "align", toks[i+2])
				i += 2
			}
		case t == "align" || t == "dereferenceable" || strings.HasPrefix(t, "dereferenceable("):
			if t == "align" {
				i++
			}
		case typ == "" && (t[0] == '{' || t[0] == '[' || t[0] == '<' || t == "ptr" || t == "void" || t == "float" || t == "double" || t == "half" || t == "fp128" || regexp.MustCompile(`^i\d+$`).MatchString(t)):
			typ = t
		}
	}
	return join(append([]string{typ}, attrs...)...)
}

// splitSpaces splits on spaces outside brackets.
func splitSpaces(s string) []string {
	var out []string
	depth, start := 0, 0
	for i, c := range s {
		switch c {
		case '{', '[', '(', '<':
			depth++
		case '}', ']', ')', '>':
			depth--
		case ' ':
			if depth == 0 {
				if i > start {
					out = append(out, s[start:i])
				}
				start = i + 1
			}
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

func normalizeDefine(line string) (string, string, bool) {
	m := defineRE.FindStringSubmatch(line)
	if m == nil {
		return "", "", false
	}
	rt := splitSpaces(m[1])
	var ret []string
	for _, t := range rt {
		if t == "zeroext" || t == "signext" {
			ret = append(ret, t)
		} else if t != "noundef" && !strings.HasPrefix(t, "range(") && t != "nonnull" && t != "noalias" && !strings.HasPrefix(t, "align") && !strings.HasPrefix(t, "dereferenceable") {
			ret = append(ret, t)
		}
	}
	var ps []string
	for _, p := range splitTop(m[3]) {
		ps = append(ps, normalizeLLVMParam(p))
	}
	// Return attributes like `align 8` leave a bare number; drop it.
	var r2 []string
	for _, t := range ret {
		if regexp.MustCompile(`^\d+$`).MatchString(t) {
			continue
		}
		r2 = append(r2, t)
	}
	return m[2], strings.Join(r2, " ") + " (" + strings.Join(ps, ", ") + ")", true
}

// TestAbiAgainstRustc computes the FnAbi of every function in
// testdata/abi.rs (extern "C"/"system"/"sysv64"/"C-unwind" with struct,
// union, array, enum and scalar shapes, register exhaustion, and Rust-ABI
// functions) and compares the LLVM-level signature with what rustc emits
// (testdata/abi.expected, regenerated by -update from --emit=llvm-ir).
func TestAbiAgainstRustc(t *testing.T) {
	src := mustRead(t, "testdata/abi.rs")
	if *update {
		ll := filepath.Join(t.TempDir(), "abi.ll")
		cmd := exec.Command(rustcPath(t), "--edition", "2024", "--crate-type", "lib", "--emit=llvm-ir",
			"-C", "opt-level=0", "-C", "panic=abort", "-o", ll, "abi.rs")
		cmd.Dir = "testdata"
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("rustc: %v\n%s", err, out)
		}
		var b strings.Builder
		for _, l := range strings.Split(mustRead(t, ll), "\n") {
			if name, sig, ok := normalizeDefine(l); ok {
				fmt.Fprintf(&b, "%s: %s\n", name, sig)
			}
		}
		if err := os.WriteFile("testdata/abi.expected", []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]string{}
	for _, l := range strings.Split(mustRead(t, "testdata/abi.expected"), "\n") {
		if i := strings.Index(l, ": "); i > 0 {
			want[l[:i]] = l[i+2:]
		}
	}
	e := newTestEnv(t, mustRead(t, "testdata/prelude.rs"))
	items := rsParse(src)
	e.addItems(items)
	n, nc := 0, 0
	for _, it := range items {
		if it.kind != "fn" {
			continue
		}
		n++
		abi, _ := ty.ParseAbi(it.abi)
		if !abi.IsRustic() {
			nc++
		}
		var in []*ty.Ty
		for _, a := range it.inputs {
			in = append(in, e.conv(a, nil))
		}
		sig := ty.NewFnSig(in, e.conv(it.output, nil), false, ty.Safe, abi)
		fa, err := e.tcx.FnAbiOfFnPtr(ty.FullyMonomorphized, sig)
		if err != nil {
			t.Errorf("%s: %v", it.name, err)
			continue
		}
		got := renderFnAbi(fa)
		if got != want[it.name] {
			t.Errorf("%s (%s):\nwant %s\n got %s", it.name, it.abi, want[it.name], got)
		}
	}
	if nc < 80 {
		t.Errorf("only %d non-Rust signatures", nc)
	}
	t.Logf("%d signatures compared (%d C-family)", n, nc)
}
