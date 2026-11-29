package typeck

// The node-type comparator against real rustc's `-Zunpretty=hir,typed`.
//
// rustc_driver_impl's HirTypedAnn wraps every expression rustc_hir_pretty
// prints in `(` … ` as T)`, emitting ` as T)` when the expression has been
// printed completely; the annotations therefore appear in post-order of
// the print walk. rustcTypedExprs parses those annotations back, per item;
// exprsInPrintOrder and ownerExprsInPrintOrder walk our HIR in exactly
// rustc_hir_pretty's print order (rustc_hir_pretty/src/lib.rs), so the two
// sequences can be compared element-wise.
//
// Items are keyed as testCrate.itemKey names them. An item's sequence holds
// every annotation printed while printing the item: its signature (anon
// consts in types), its body, the bodies of closures, inline consts and
// anon consts nested in it, and items nested in its body. Items printed in
// a module or impl/trait block are separate keys.
//
// Type strings are normalized by normTy: whitespace runs collapse to one
// space; closure, coroutine and async-block types `{closure@t.rs:L:C:
// L:C}` become `{closure}` (likewise `{async closure}`, `{coroutine}`,
// `{async block}`, …, and `{async fn body of f()}` becomes `{async fn
// body}`); paths are cut to their last segment (`t::geo::Point` and
// `geo::Point` become `Point`; segments after `>` or `<..>` args are
// kept: `<T as Tr>::A`, `Option::<u8>::Some`), because rustc prints
// trimmed paths (trimmed_def_paths) and gorustc prints full ones; lifetimes (erased in gorustc) are removed: `for<'a> `
// binders, `'a ` in references, `+ 'a` bounds and lifetime generic
// arguments, and the parentheses of `&(dyn Tr + 'a)` that become
// redundant.

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// typedAnnot is one `(expr as T)` annotation: the printed expression and
// its type, both normalized.
type typedAnnot struct {
	Expr string
	Ty   string
}

var (
	fnBodyTyRe   = regexp.MustCompile(`\{((?:async |gen |async gen )fn body) of [^{}]*\}`)
	forLtRe      = regexp.MustCompile(`for<'[A-Za-z_]\w*(?:, '[A-Za-z_]\w*)*> `)
	ltSpaceRe    = regexp.MustCompile(`'[A-Za-z_]\w* `)
	ltPlusRe     = regexp.MustCompile(` \+ '[A-Za-z_]\w*`)
	ltOnlyArgRe  = regexp.MustCompile(`<'[A-Za-z_]\w*>`)
	ltFirstArgRe = regexp.MustCompile(`<'[A-Za-z_]\w*, `)
	ltArgRe      = regexp.MustCompile(`, '[A-Za-z_]\w*`)
	coroutineRe  = regexp.MustCompile(`\{[a-z]+(?: [a-z]+)*@`)
	pathPrefixRe = regexp.MustCompile(`(^|[^A-Za-z0-9_>])(?:[A-Za-z_][A-Za-z0-9_]*::)+([A-Za-z_])`)
)

// normTy normalizes a printed type (see the file comment).
func normTy(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = stripCoroutineSpans(s)
	s = fnBodyTyRe.ReplaceAllString(s, "{$1}")
	// Lifetimes are erased in gorustc's types.
	s = forLtRe.ReplaceAllString(s, "")
	s = ltPlusRe.ReplaceAllString(s, "")
	s = ltOnlyArgRe.ReplaceAllString(s, "")
	s = ltFirstArgRe.ReplaceAllString(s, "<")
	s = ltArgRe.ReplaceAllString(s, "")
	s = ltSpaceRe.ReplaceAllString(s, "")
	s = pathPrefixRe.ReplaceAllString(s, "$1$2")
	return unparenDyn(s)
}

func isIdentByte(b byte) bool {
	return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

// skipBalanced returns the index after the bracket group starting at i.
func skipBalanced(s string, i int) int {
	depth := 0
	for k := i; k < len(s); k++ {
		switch s[k] {
		case '(', '[', '<', '{':
			depth++
		case ')', ']', '>', '}':
			depth--
			if depth == 0 {
				return k + 1
			}
		}
	}
	return len(s)
}

// stripCoroutineSpans rewrites `{closure@...}` (any `{words@...}`, the
// part after `@` possibly containing braces) to `{closure}`.
func stripCoroutineSpans(s string) string {
	for {
		loc := coroutineRe.FindStringIndex(s)
		if loc == nil {
			return s
		}
		depth, end := 0, -1
		for i := loc[0]; i < len(s); i++ {
			switch s[i] {
			case '{':
				depth++
			case '}':
				depth--
			}
			if depth == 0 {
				end = i
				break
			}
		}
		if end < 0 {
			return s
		}
		s = s[:loc[1]-1] + "}" + s[end+1:]
	}
}

// unparenDyn drops the parentheses rustc puts around a trait object behind
// a reference or pointer once its lifetime bound is erased: `&(dyn Tr)`.
func unparenDyn(s string) string {
	for {
		i := strings.Index(s, "(dyn ")
		for i >= 0 && !(strings.HasSuffix(s[:i], "&") || strings.HasSuffix(s[:i], "mut ") || strings.HasSuffix(s[:i], "const ")) {
			j := strings.Index(s[i+1:], "(dyn ")
			if j < 0 {
				i = -1
				break
			}
			i += 1 + j
		}
		if i < 0 {
			return s
		}
		depth := 0
		for k := i; k < len(s); k++ {
			switch s[k] {
			case '(':
				depth++
			case ')':
				depth--
			}
			if depth == 0 {
				s = s[:i] + s[i+1:k] + s[k+1:]
				break
			}
		}
	}
}

// ---- tokenizer ----

type ptok struct {
	text   string
	lo, hi int
}

// tokenizeHir splits pretty-printed HIR into tokens, dropping whitespace
// and comments. String, byte string, raw string and char literals are
// single tokens; `->`, `=>` and `::` are single tokens.
func tokenizeHir(src string) ([]ptok, error) {
	var out []ptok
	i := 0
	isIdent := func(b byte) bool {
		return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b >= 0x80
	}
	for i < len(src) {
		b := src[i]
		switch {
		case b == ' ' || b == '\t' || b == '\n' || b == '\r':
			i++
		case strings.HasPrefix(src[i:], "//"):
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case strings.HasPrefix(src[i:], "/*"):
			depth := 0
			for i < len(src) {
				if strings.HasPrefix(src[i:], "/*") {
					depth++
					i += 2
				} else if strings.HasPrefix(src[i:], "*/") {
					depth--
					i += 2
					if depth == 0 {
						break
					}
				} else {
					i++
				}
			}
		case b == '"' || (b == 'b' || b == 'c') && i+1 < len(src) && src[i+1] == '"':
			j := i
			if b != '"' {
				j++
			}
			j++
			for j < len(src) && src[j] != '"' {
				if src[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(src) {
				return nil, fmt.Errorf("unterminated string at %d", i)
			}
			out = append(out, ptok{src[i : j+1], i, j + 1})
			i = j + 1
		case (b == 'r' || (b == 'b' || b == 'c') && i+1 < len(src) && src[i+1] == 'r') && rawStringStart(src[i:]):
			j := i
			for src[j] != '#' && src[j] != '"' {
				j++
			}
			hashes := 0
			for src[j] == '#' {
				hashes++
				j++
			}
			end := "\"" + strings.Repeat("#", hashes)
			k := strings.Index(src[j+1:], end)
			if k < 0 {
				return nil, fmt.Errorf("unterminated raw string at %d", i)
			}
			hi := j + 1 + k + len(end)
			out = append(out, ptok{src[i:hi], i, hi})
			i = hi
		case b == '\'' || b == 'b' && i+1 < len(src) && src[i+1] == '\'':
			j := i
			if b == 'b' {
				j++
			}
			// A char literal is 'x', '\..' (escape); otherwise a lifetime.
			if j+2 < len(src) && (src[j+1] == '\\' || src[j+2] == '\'' || src[j+1] >= 0x80) {
				k := j + 1
				if src[k] == '\\' {
					k += 2
				}
				for k < len(src) && src[k] != '\'' {
					k++
				}
				out = append(out, ptok{src[i : k+1], i, k + 1})
				i = k + 1
				break
			}
			k := j + 1
			for k < len(src) && isIdent(src[k]) {
				k++
			}
			out = append(out, ptok{src[i:k], i, k})
			i = k
		case isIdent(b):
			j := i
			for j < len(src) && (isIdent(src[j]) || src[j] == '.' && j+1 < len(src) && src[j+1] >= '0' && src[j+1] <= '9' && b >= '0' && b <= '9') {
				j++
			}
			out = append(out, ptok{src[i:j], i, j})
			i = j
		default:
			n := 1
			for _, op := range []string{"->", "=>", "::"} {
				if strings.HasPrefix(src[i:], op) {
					n = 2
				}
			}
			out = append(out, ptok{src[i : i+n], i, i + n})
			i += n
		}
	}
	return out, nil
}

func rawStringStart(s string) bool {
	i := 0
	if s[i] == 'b' || s[i] == 'c' {
		i++
	}
	if i >= len(s) || s[i] != 'r' {
		return false
	}
	i++
	for i < len(s) && s[i] == '#' {
		i++
	}
	return i < len(s) && s[i] == '"'
}

// ---- annotation parser ----

type hirTypedParser struct {
	src   string
	toks  []ptok
	match []int // index of the matching bracket, -1 for non-brackets
	// annots are the annotations by closing-paren token index.
	annots map[int]typedAnnot
	out    map[string][]typedAnnot
}

func isOpen(s string) bool  { return s == "(" || s == "[" || s == "{" }
func isClose(s string) bool { return s == ")" || s == "]" || s == "}" }

// parseHirTyped parses a hir,typed text into the annotations of each item.
func parseHirTyped(src string) (map[string][]typedAnnot, error) {
	toks, err := tokenizeHir(src)
	if err != nil {
		return nil, err
	}
	p := &hirTypedParser{src: src, toks: toks, match: make([]int, len(toks)), annots: map[int]typedAnnot{}, out: map[string][]typedAnnot{}}
	var stack []int
	for i, t := range toks {
		p.match[i] = -1
		switch {
		case isOpen(t.text):
			stack = append(stack, i)
		case isClose(t.text):
			if len(stack) == 0 {
				return nil, fmt.Errorf("unbalanced %q at byte %d", t.text, t.lo)
			}
			o := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			p.match[o], p.match[i] = i, o
			if t.text == ")" {
				if toks[o].text != "(" {
					return nil, fmt.Errorf("mismatched %q at byte %d", t.text, t.lo)
				}
				if a, ok := p.annotation(o, i); ok {
					p.annots[i] = a
				}
			}
		}
	}
	if len(stack) != 0 {
		return nil, fmt.Errorf("unclosed %q at byte %d", toks[stack[0]].text, toks[stack[0]].lo)
	}
	if err := p.items(0, len(toks), ""); err != nil {
		return nil, err
	}
	return p.out, nil
}

// annotation recognizes the group toks[o..c] as `(expr as T)`: the
// annotation's `as` is the last `as` directly inside the group whose
// remainder is balanced in angle brackets (a type's own `as` only occurs
// inside `<T as Trait>`).
func (p *hirTypedParser) annotation(o, c int) (typedAnnot, bool) {
	var cands []int
	for i := o + 1; i < c; i++ {
		if p.match[i] > i {
			i = p.match[i]
			continue
		}
		if p.toks[i].text == "as" {
			cands = append(cands, i)
		}
	}
	for k := len(cands) - 1; k >= 0; k-- {
		a := cands[k]
		if a+1 >= c {
			continue
		}
		bal := 0
		for i := a + 1; i < c; i++ {
			switch p.toks[i].text {
			case "<":
				bal++
			case ">":
				bal--
			}
		}
		if bal != 0 {
			continue
		}
		expr := p.src[p.toks[o].hi:p.toks[a].lo]
		tyText := p.src[p.toks[a].hi:p.toks[c].lo]
		return typedAnnot{Expr: strings.Join(strings.Fields(expr), " "), Ty: normTy(tyText)}, true
	}
	return typedAnnot{}, false
}

// collect returns the annotations closed in toks[lo:hi], in order.
func (p *hirTypedParser) collect(lo, hi int) []typedAnnot {
	out := []typedAnnot{}
	for i := lo; i < hi; i++ {
		if a, ok := p.annots[i]; ok {
			out = append(out, a)
		}
	}
	return out
}

func (p *hirTypedParser) add(key string, lo, hi int) {
	k := key
	for n := 2; ; n++ {
		if _, dup := p.out[k]; !dup {
			break
		}
		k = fmt.Sprintf("%s#%d", key, n)
	}
	p.out[k] = p.collect(lo, hi)
}

func (p *hirTypedParser) text(lo, hi int) string {
	if lo >= hi {
		return ""
	}
	return stripSpace(p.src[p.toks[lo].lo:p.toks[hi-1].hi])
}

// skipTo returns the index of the first token in [i, hi) at bracket depth
// 0 for which stop returns true, or hi.
func (p *hirTypedParser) skipTo(i, hi int, stop func(int) bool) int {
	for ; i < hi; i++ {
		if stop(i) {
			return i
		}
		if p.match[i] > i {
			i = p.match[i]
		}
	}
	return hi
}

// items parses a list of items in toks[lo:hi]; prefix is the key prefix.
func (p *hirTypedParser) items(lo, hi int, prefix string) error {
	i := lo
	for i < hi {
		t := p.toks[i].text
		switch t {
		case "#":
			// Attribute: `#[..]` or `#![..]`.
			j := i + 1
			if j < hi && p.toks[j].text == "!" {
				j++
			}
			if j >= hi || p.toks[j].text != "[" {
				return fmt.Errorf("bad attribute at byte %d", p.toks[i].lo)
			}
			i = p.match[j] + 1
			continue
		case "pub", "unsafe", "async", "default", "safe", "auto", "final":
			i++
			if t == "pub" && i < hi && p.toks[i].text == "(" {
				i = p.match[i] + 1
			}
			continue
		case "extern":
			j := i + 1
			if j < hi && strings.HasPrefix(p.toks[j].text, "\"") {
				j++
			}
			if j < hi && p.toks[j].text == "{" {
				if err := p.items(j+1, p.match[j], prefix); err != nil {
					return err
				}
				i = p.match[j] + 1
				continue
			}
			if j < hi && p.toks[j].text == "crate" {
				i = p.skipTo(j, hi, func(k int) bool { return p.toks[k].text == ";" }) + 1
				continue
			}
			i = j
			continue
		case "fn":
			name := p.toks[i+1].text
			start := i
			end := p.skipTo(i+2, hi, func(k int) bool {
				s := p.toks[k].text
				return s == ";" || s == "(" && k+1 < hi && p.toks[k+1].text == "{"
			})
			if end < hi && p.toks[end].text == "(" {
				end = p.match[end]
			}
			p.add(prefix+name, start, end+1)
			i = end + 1
			continue
		case "const":
			if i+1 < hi && (p.toks[i+1].text == "fn" || p.toks[i+1].text == "unsafe" || p.toks[i+1].text == "async" || p.toks[i+1].text == "extern") {
				i++
				continue
			}
			fallthrough
		case "static":
			j := i + 1
			if p.toks[j].text == "mut" {
				j++
			}
			name := p.toks[j].text
			end := p.skipTo(j, hi, func(k int) bool { return p.toks[k].text == ";" })
			if name != "_" {
				p.add(prefix+name, i, end+1)
			}
			i = end + 1
			continue
		case "struct", "enum", "union", "type":
			name := p.toks[i+1].text
			end := p.skipTo(i+2, hi, func(k int) bool {
				s := p.toks[k].text
				return s == ";" || s == "{" && t != "type"
			})
			if end < hi && p.toks[end].text == "{" {
				end = p.match[end]
			}
			p.add(prefix+name, i, end+1)
			i = end + 1
			continue
		case "use":
			i = p.skipTo(i, hi, func(k int) bool { return p.toks[k].text == ";" }) + 1
			continue
		case "mod":
			name := p.toks[i+1].text
			j := i + 2
			if p.toks[j].text != "{" {
				return fmt.Errorf("bad module %s", name)
			}
			if err := p.items(j+1, p.match[j], prefix+name+"::"); err != nil {
				return err
			}
			i = p.match[j] + 1
			continue
		case "trait":
			name := p.toks[i+1].text
			end := p.skipTo(i+2, hi, func(k int) bool { s := p.toks[k].text; return s == "{" || s == ";" })
			if end < hi && p.toks[end].text == "{" {
				if err := p.items(end+1, p.match[end], prefix+name+"::"); err != nil {
					return err
				}
				end = p.match[end]
			}
			i = end + 1
			continue
		case "impl":
			j := i + 1
			if p.toks[j].text == "<" {
				depth := 0
				for ; j < hi; j++ {
					switch p.toks[j].text {
					case "<":
						depth++
					case ">":
						depth--
					}
					if p.match[j] > j {
						j = p.match[j]
					}
					if depth == 0 {
						break
					}
				}
				j++
			}
			for j < hi && (p.toks[j].text == "const" || p.toks[j].text == "!") {
				j++
			}
			open := p.skipTo(j, hi, func(k int) bool { return p.toks[k].text == "{" })
			whereAt := p.skipTo(j, open, func(k int) bool { return p.toks[k].text == "where" })
			forAt := p.skipTo(j, whereAt, func(k int) bool { return p.toks[k].text == "for" })
			var name string
			if forAt < whereAt {
				name = "<" + p.text(forAt+1, whereAt) + " as " + p.text(j, forAt) + ">"
			} else {
				name = p.text(j, whereAt)
			}
			if err := p.items(open+1, p.match[open], prefix+name+"::"); err != nil {
				return err
			}
			i = p.match[open] + 1
			continue
		case "macro_rules", "macro":
			open := p.skipTo(i, hi, func(k int) bool { return isOpen(p.toks[k].text) })
			i = p.match[open] + 1
			if i < hi && p.toks[i].text == ";" {
				i++
			}
			continue
		case ";":
			i++
			continue
		}
		return fmt.Errorf("unrecognized item token %q at byte %d", t, p.toks[i].lo)
	}
	return nil
}

// rustcTypedAnnots parses a `-Zunpretty=hir,typed` file into the
// annotations of each item.
func rustcTypedAnnots(t testing.TB, path string) map[string][]typedAnnot {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("harness: %v", err)
	}
	m, err := parseHirTyped(string(b))
	if err != nil {
		t.Fatalf("harness: %s: %v", path, err)
	}
	return m
}

// rustcTypedExprs returns, per item (see testCrate.itemKey), the
// normalized types of the expressions rustc printed in a
// `-Zunpretty=hir,typed` file, in print order.
func rustcTypedExprs(t testing.TB, path string) map[string][]string {
	out := map[string][]string{}
	for k, as := range rustcTypedAnnots(t, path) {
		tys := make([]string, len(as))
		for i, a := range as {
			tys[i] = a.Ty
		}
		out[k] = tys
	}
	return out
}

// ---- our print-order walk ----

// printWalker visits HIR in rustc_hir_pretty's print order and records
// every expression when its printing completes.
type printWalker struct {
	tcx *middle.Ctxt
	out []*hir.Expr
}

// exprsInPrintOrder returns the expressions of body (its value expression
// and everything nested in it, nested bodies and items included) in the
// order rustc_hir_pretty prints their type annotations.
func exprsInPrintOrder(tcx *middle.Ctxt, body *hir.Body) []*hir.Expr {
	w := &printWalker{tcx: tcx}
	w.expr(body.Value)
	return w.out
}

// ownerExprsInPrintOrder is exprsInPrintOrder for a whole item, trait
// item, impl item or foreign item, signature included.
func ownerExprsInPrintOrder(tcx *middle.Ctxt, owner base.DefId) []*hir.Expr {
	w := &printWalker{tcx: tcx}
	switch n := tcx.HirOwnerNodes(owner).OwnerNode().(type) {
	case *hir.Item:
		w.item(n)
	case *hir.TraitItem:
		w.traitItem(n)
	case *hir.ImplItem:
		w.implItem(n)
	case *hir.ForeignItem:
		w.foreignItem(n)
	default:
		base.Bugf("harness: ownerExprsInPrintOrder of %T", n)
	}
	return w.out
}

func (w *printWalker) nestedBody(id hir.BodyId) { w.expr(w.tcx.HirBody(id).Value) }

func (w *printWalker) bodyParamPat(id hir.BodyId, i int) { w.pat(w.tcx.HirBody(id).Params[i].Pat) }

func (w *printWalker) item(it *hir.Item) {
	switch k := it.Kind.(type) {
	case *hir.ItemStatic:
		w.ty(k.Ty)
		w.nestedBody(k.Body)
	case *hir.ItemConst:
		w.genericParams(k.Generics)
		w.ty(k.Ty)
		w.constItemRhs(k.Rhs)
		w.whereClause(k.Generics)
	case *hir.ItemFn:
		var body *hir.BodyId
		if k.HasBody {
			body = &k.Body
		}
		w.fn(k.Generics, k.Sig.Decl, body)
		if body != nil {
			w.nestedBody(k.Body)
		}
	case *hir.ItemMod:
		for _, id := range k.Mod.ItemIds {
			w.item(w.tcx.HirExpectItem(id.OwnerId))
		}
	case *hir.ItemForeignMod:
		for _, id := range k.Items {
			w.foreignItem(w.tcx.HirExpectForeignItem(id.OwnerId))
		}
	case *hir.ItemGlobalAsm:
		w.inlineAsm(k.Asm)
	case *hir.ItemTyAlias:
		w.genericParams(k.Generics)
		w.whereClause(k.Generics)
		w.ty(k.Ty)
	case *hir.ItemEnum:
		w.genericParams(k.Generics)
		w.whereClause(k.Generics)
		for _, v := range k.Def.Variants {
			w.variantData(v.Data, nil)
			if v.DisrExpr != nil {
				w.nestedBody(v.DisrExpr.Body)
			}
		}
	case *hir.ItemStruct:
		w.genericParams(k.Generics)
		w.variantData(k.Data, k.Generics)
	case *hir.ItemUnion:
		w.genericParams(k.Generics)
		w.variantData(k.Data, k.Generics)
	case *hir.Impl:
		w.genericParams(k.Generics)
		if k.OfTrait != nil {
			w.path(k.OfTrait.TraitRef.Path)
		}
		w.ty(k.SelfTy)
		w.whereClause(k.Generics)
		for _, id := range k.Items {
			w.implItem(w.tcx.HirExpectImplItem(id.OwnerId))
		}
	case *hir.ItemTrait:
		w.genericParams(k.Generics)
		w.bounds(k.Bounds)
		w.whereClause(k.Generics)
		for _, id := range k.Items {
			w.traitItem(w.tcx.HirExpectTraitItem(id.OwnerId))
		}
	case *hir.ItemTraitAlias:
		w.genericParams(k.Generics)
		w.bounds(k.Bounds)
		w.whereClause(k.Generics)
	}
}

// variantData is print_struct's field part; generics is nil for variants.
func (w *printWalker) variantData(d *hir.VariantData, g *hir.Generics) {
	if d.Kind == hir.VariantStruct {
		w.whereClause(g)
		for _, f := range d.Fields {
			w.ty(f.Ty)
		}
		return
	}
	for _, f := range d.Fields {
		w.ty(f.Ty)
	}
	w.whereClause(g)
}

func (w *printWalker) traitItem(ti *hir.TraitItem) {
	switch k := ti.Kind.(type) {
	case *hir.TraitItemConst:
		w.genericParams(ti.Generics)
		w.ty(k.Ty)
		if k.Rhs != nil {
			w.constItemRhs(k.Rhs)
		}
		w.whereClause(ti.Generics)
	case *hir.TraitItemFn:
		if k.Trait.Provided {
			w.fn(ti.Generics, k.Sig.Decl, &k.Trait.Body)
			w.nestedBody(k.Trait.Body)
		} else {
			w.fn(ti.Generics, k.Sig.Decl, nil)
		}
	case *hir.TraitItemType:
		w.genericParams(ti.Generics)
		w.bounds(k.Bounds)
		w.whereClause(ti.Generics)
		if k.Default != nil {
			w.ty(k.Default)
		}
	}
}

func (w *printWalker) implItem(ii *hir.ImplItem) {
	switch k := ii.Kind.(type) {
	case *hir.ImplItemConst:
		w.genericParams(ii.Generics)
		w.ty(k.Ty)
		w.constItemRhs(k.Rhs)
		w.whereClause(ii.Generics)
	case *hir.ImplItemFn:
		w.fn(ii.Generics, k.Sig.Decl, &k.Body)
		w.nestedBody(k.Body)
	case *hir.ImplItemType:
		w.genericParams(ii.Generics)
		w.whereClause(ii.Generics)
		w.ty(k.Ty)
	}
}

func (w *printWalker) foreignItem(fi *hir.ForeignItem) {
	switch k := fi.Kind.(type) {
	case *hir.ForeignItemFn:
		w.fn(k.Generics, k.Sig.Decl, nil)
	case *hir.ForeignItemStatic:
		w.ty(k.Ty)
	}
}

// fn is print_fn: generic params, then per parameter its pattern (from
// the body) and type, the return type and the where clause.
func (w *printWalker) fn(g *hir.Generics, d *hir.FnDecl, body *hir.BodyId) {
	w.genericParams(g)
	for i, in := range d.Inputs {
		if i == 0 && d.ImplicitSelf.HasImplicitSelf() {
			continue
		}
		if body != nil {
			w.bodyParamPat(*body, i)
		}
		w.ty(in)
	}
	if d.Output.Ty != nil {
		w.ty(d.Output.Ty)
	}
	w.whereClause(g)
}

func (w *printWalker) genericParams(g *hir.Generics) {
	if g == nil {
		return
	}
	for _, p := range g.Params {
		switch k := p.Kind.(type) {
		case *hir.GenericParamType:
			if k.Default != nil {
				w.ty(k.Default)
			}
		case *hir.GenericParamConst:
			w.ty(k.Ty)
			if k.Default != nil {
				w.constArg(k.Default)
			}
		}
	}
}

func (w *printWalker) whereClause(g *hir.Generics) {
	if g == nil {
		return
	}
	for _, p := range g.Predicates {
		if p.BoundedTy != nil {
			w.ty(p.BoundedTy)
		}
		w.bounds(p.Bounds)
	}
}

func (w *printWalker) bounds(bs []*hir.PolyTraitRef) {
	for _, b := range bs {
		w.path(b.TraitRef.Path)
	}
}

func (w *printWalker) constItemRhs(r *hir.ConstItemRhs) {
	if r.Direct != nil {
		w.constArg(r.Direct)
		return
	}
	w.nestedBody(r.Body)
}

func (w *printWalker) ty(t *hir.Ty) {
	switch k := t.Kind.(type) {
	case *hir.TySlice:
		w.ty(k.Elem)
	case *hir.TyPtr:
		w.ty(k.Elem)
	case *hir.TyRef:
		w.ty(k.Elem)
	case *hir.TyTup:
		for _, e := range k.Elems {
			w.ty(e)
		}
	case *hir.FnPtrTy:
		w.fn(nil, k.Decl, nil)
	case *hir.UnsafeBinderTy:
		w.ty(k.Inner)
	case *hir.TyTraitAscription:
		w.bounds(k.Bounds)
	case *hir.TyPath:
		w.qpath(k.QPath)
	case *hir.TyTraitObject:
		w.bounds(k.Bounds)
	case *hir.TyArray:
		w.ty(k.Elem)
		w.constArg(k.Len)
	case *hir.TyPattern:
		w.ty(k.Base)
		w.tyPat(k.Pat)
	case *hir.TyFieldOf:
		w.ty(k.Base)
	case *hir.TyView:
		w.ty(k.Base)
	}
}

func (w *printWalker) tyPat(p *hir.TyPat) {
	switch k := p.Kind.(type) {
	case *hir.TyPatRange:
		w.constArg(k.Start)
		w.constArg(k.End)
	case *hir.TyPatOr:
		for _, q := range k.Pats {
			w.tyPat(q)
		}
	}
}

func (w *printWalker) qpath(q hir.QPath) {
	switch q := q.(type) {
	case *hir.QPathResolved:
		if q.QSelf != nil {
			w.ty(q.QSelf)
		}
		w.path(q.Path)
	case *hir.QPathTypeRelative:
		w.ty(q.QSelf)
		w.genericArgs(q.Segment.Args)
	}
}

func (w *printWalker) path(p *hir.Path) {
	for _, s := range p.Segments {
		w.genericArgs(s.Args)
	}
}

func (w *printWalker) genericArgs(a *hir.GenericArgs) {
	if a == nil {
		return
	}
	for _, arg := range a.Args {
		switch arg := arg.(type) {
		case *hir.Ty:
			w.ty(arg)
		case *hir.ConstArg:
			w.constArg(arg)
		}
	}
	for _, c := range a.Constraints {
		w.genericArgs(c.GenArgs)
		switch k := c.Kind.(type) {
		case *hir.ConstraintEquality:
			switch term := k.Term.(type) {
			case *hir.Ty:
				w.ty(term)
			case *hir.ConstArg:
				w.constArg(term)
			}
		case *hir.ConstraintBound:
			w.bounds(k.Bounds)
		}
	}
}

func (w *printWalker) constArg(c *hir.ConstArg) {
	switch k := c.Kind.(type) {
	case *hir.ConstArgTup:
		for _, e := range k.Elems {
			w.constArg(e)
		}
	case *hir.ConstArgStruct:
		w.qpath(k.QPath)
		for _, f := range k.Fields {
			w.constArg(f.Expr)
		}
	case *hir.ConstArgTupleCall:
		w.qpath(k.QPath)
		for _, a := range k.Args {
			w.constArg(a)
		}
	case *hir.ConstArgPath:
		w.qpath(k.QPath)
	case *hir.ConstArgAnon:
		w.nestedBody(k.Anon.Body)
	}
}

// condParen is print_expr_cond_paren: a DropTemps is printed as its
// operand, without an annotation of its own.
func (w *printWalker) condParen(e *hir.Expr) {
	if d, ok := e.Kind.(*hir.ExprDropTemps); ok {
		w.expr(d.Expr)
		return
	}
	w.expr(e)
}

func (w *printWalker) expr(e *hir.Expr) {
	switch k := e.Kind.(type) {
	case *hir.ExprArray:
		for _, x := range k.Elems {
			w.expr(x)
		}
	case *hir.ConstBlock:
		w.nestedBody(k.Body)
	case *hir.ExprRepeat:
		w.expr(k.Elem)
		w.constArg(k.Count)
	case *hir.ExprStruct:
		w.qpath(k.QPath)
		for _, f := range k.Fields {
			w.expr(f.Expr)
		}
		if k.Tail.Kind == hir.StructTailBase {
			w.expr(k.Tail.Base)
		}
	case *hir.ExprTup:
		for _, x := range k.Elems {
			w.expr(x)
		}
	case *hir.ExprCall:
		w.condParen(k.Fn)
		for _, a := range k.Args {
			w.expr(a)
		}
	case *hir.ExprMethodCall:
		w.condParen(k.Receiver)
		if a := k.Segment.Args; a != nil && (len(a.Args) != 0 || len(a.Constraints) != 0) {
			w.genericArgs(a)
		}
		for _, a := range k.Args {
			w.expr(a)
		}
	case *hir.ExprUse:
		w.expr(k.Expr)
	case *hir.ExprBinary:
		w.condParen(k.Lhs)
		w.condParen(k.Rhs)
	case *hir.ExprUnary:
		w.condParen(k.Expr)
	case *hir.ExprAddrOf:
		w.condParen(k.Expr)
	case *hir.ExprCast:
		w.condParen(k.Expr)
		w.ty(k.Ty)
	case *hir.ExprType:
		w.expr(k.Expr)
		w.ty(k.Ty)
	case *hir.ExprDropTemps:
		w.expr(k.Expr)
	case *hir.LetExpr:
		w.pat(k.Pat)
		if k.Ty != nil {
			w.ty(k.Ty)
		}
		w.condParen(k.Init)
	case *hir.ExprIf:
		w.ifExpr(k)
	case *hir.ExprLoop:
		w.block(k.Body)
	case *hir.ExprMatch:
		w.condParen(k.Scrutinee)
		for _, a := range k.Arms {
			w.pat(a.Pat)
			if a.Guard != nil {
				w.expr(a.Guard)
			}
			if b, ok := a.Body.Kind.(*hir.ExprBlock); ok {
				w.block(b.Block)
			} else {
				w.expr(a.Body)
			}
		}
	case *hir.Closure:
		for i, in := range k.FnDecl.Inputs {
			w.bodyParamPat(k.Body, i)
			if _, infer := in.Kind.(*hir.TyInfer); !infer {
				w.ty(in)
			}
		}
		if k.FnDecl.Output.Ty != nil {
			w.ty(k.FnDecl.Output.Ty)
		}
		w.nestedBody(k.Body)
	case *hir.ExprBlock:
		w.block(k.Block)
	case *hir.ExprAssign:
		w.condParen(k.Lhs)
		w.condParen(k.Rhs)
	case *hir.ExprAssignOp:
		w.condParen(k.Lhs)
		w.condParen(k.Rhs)
	case *hir.ExprFieldAccess:
		w.condParen(k.Expr)
	case *hir.ExprIndex:
		w.condParen(k.Base)
		w.expr(k.Index)
	case *hir.ExprPath:
		w.qpath(k.QPath)
	case *hir.ExprBreak:
		if k.Value != nil {
			w.condParen(k.Value)
		}
	case *hir.ExprRet:
		if k.Value != nil {
			w.condParen(k.Value)
		}
	case *hir.ExprBecome:
		w.condParen(k.Expr)
	case *hir.InlineAsm:
		w.inlineAsm(k)
	case *hir.ExprOffsetOf:
		w.ty(k.Container)
	case *hir.ExprUnsafeBinderCast:
		w.expr(k.Expr)
		if k.Ty != nil {
			w.ty(k.Ty)
		}
	case *hir.ExprYield:
		w.condParen(k.Value)
	}
	w.out = append(w.out, e)
}

// ifExpr is print_if: the `then` block and `else` blocks/ifs are printed
// without annotations of their own.
func (w *printWalker) ifExpr(k *hir.ExprIf) {
	w.condParen(k.Cond)
	w.block(k.Then.Kind.(*hir.ExprBlock).Block)
	for els := k.Else; els != nil; {
		switch ek := els.Kind.(type) {
		case *hir.ExprIf:
			w.condParen(ek.Cond)
			w.block(ek.Then.Kind.(*hir.ExprBlock).Block)
			els = ek.Else
		case *hir.ExprBlock:
			w.block(ek.Block)
			els = nil
		default:
			base.Bugf("harness: if with a %T alternative", ek)
		}
	}
}

func (w *printWalker) inlineAsm(a *hir.InlineAsm) {
	for _, op := range a.Operands {
		switch o := op.Op.(type) {
		case *hir.AsmIn:
			w.expr(o.Expr)
		case *hir.AsmOut:
			if o.Expr != nil {
				w.expr(o.Expr)
			}
		case *hir.AsmInOut:
			w.expr(o.Expr)
		case *hir.AsmSplitInOut:
			w.expr(o.InExpr)
			if o.OutExpr != nil {
				w.expr(o.OutExpr)
			}
		case *hir.AsmConst:
			w.nestedBody(o.AnonConst.Body)
		case *hir.AsmSymFn:
			w.expr(o.Expr)
		case *hir.AsmSymStatic:
			w.qpath(o.QPath)
		case *hir.AsmLabel:
			w.block(o.Block)
		}
	}
}

func (w *printWalker) block(b *hir.Block) {
	for _, s := range b.Stmts {
		switch k := s.Kind.(type) {
		case *hir.LetStmt:
			w.pat(k.Pat)
			if k.Ty != nil {
				w.ty(k.Ty)
			}
			if k.Init != nil {
				w.expr(k.Init)
			}
			if k.Els != nil {
				w.block(k.Els)
			}
		case *hir.StmtItem:
			w.item(w.tcx.HirExpectItem(k.Item.OwnerId))
		case *hir.StmtExpr:
			w.expr(k.Expr)
		case *hir.StmtSemi:
			w.expr(k.Expr)
		}
	}
	if b.Expr != nil {
		w.expr(b.Expr)
	}
}

func (w *printWalker) pat(p *hir.Pat) {
	switch k := p.Kind.(type) {
	case *hir.PatBinding:
		if k.Sub != nil {
			w.pat(k.Sub)
		}
	case *hir.PatTupleStruct:
		w.qpath(k.QPath)
		for _, q := range k.Pats {
			w.pat(q)
		}
	case *hir.PatStruct:
		w.qpath(k.QPath)
		for _, f := range k.Fields {
			w.pat(f.Pat)
		}
	case *hir.PatOr:
		for _, q := range k.Pats {
			w.pat(q)
		}
	case *hir.PatTuple:
		for _, q := range k.Pats {
			w.pat(q)
		}
	case *hir.PatDeref:
		w.pat(k.Sub)
	case *hir.PatRef:
		w.pat(k.Sub)
	case *hir.PatExpr:
		w.patExpr(k)
	case *hir.PatRange:
		if k.Lo != nil {
			w.patExpr(k.Lo)
		}
		if k.Hi != nil {
			w.patExpr(k.Hi)
		}
	case *hir.PatSlice:
		for _, q := range k.Before {
			w.pat(q)
		}
		if k.Slice != nil {
			w.pat(k.Slice)
		}
		for _, q := range k.After {
			w.pat(q)
		}
	case *hir.PatGuard:
		w.pat(k.Sub)
		w.expr(k.Cond)
	}
}

func (w *printWalker) patExpr(e *hir.PatExpr) {
	if p, ok := e.Kind.(*hir.PatExprPath); ok {
		w.qpath(p.QPath)
	}
}

// ---- comparison ----

// comparableItems returns the items of the test body whose printing rustc
// keys separately (module-level items, impl and trait items), in
// definition order, with their keys.
func (c *testCrate) comparableItems() (defs []base.DefId, keys []string) {
	tcx := c.tcx
	seen := map[string]int{}
	for _, d := range c.defOrder {
		if !tcx.IsHirOwner(d) || !c.inBody(d) {
			continue
		}
		switch tcx.DefKind(d) {
		case base.DefFn, base.DefConst, base.DefStatic, base.DefStruct, base.DefEnum, base.DefUnion, base.DefTyAlias,
			base.DefAssocFn, base.DefAssocConst, base.DefAssocTy:
		default:
			continue
		}
		if !c.printedAtItemLevel(d) {
			continue
		}
		k := c.itemKey(d)
		seen[k]++
		if n := seen[k]; n > 1 {
			k = fmt.Sprintf("%s#%d", k, n)
		}
		defs, keys = append(defs, d), append(keys, k)
	}
	return defs, keys
}

// printedAtItemLevel reports whether def is printed in a module, foreign
// block, impl or trait (not inside a body).
func (c *testCrate) printedAtItemLevel(def base.DefId) bool {
	for p := c.tcx.Parent(def); ; p = c.tcx.Parent(p) {
		switch c.tcx.DefKind(p) {
		case base.DefMod:
			return true
		case base.DefImpl, base.DefTrait, base.DefForeignMod:
			continue
		}
		return false
	}
}

// exprTypeString is the normalized type of e from the typeck results of
// its enclosing body owner.
func (c *testCrate) exprTypeString(e *hir.Expr) string {
	tcx := c.tcx
	owner := tcx.HirEnclosingBodyOwner(e.HirId)
	return normTy(ty.Print(tcx, tcx.Typeck(owner).ExprTy(e)))
}

// compareHirTyped compares the node types of every comparable item with a
// `-Zunpretty=hir,typed` file; withTypes false compares only the shape
// (number of expressions and the text of literals).
func compareHirTyped(t *testing.T, c *testCrate, path string, withTypes bool) {
	t.Helper()
	ref := rustcTypedAnnots(t, path)
	defs, keys := c.comparableItems()
	used := map[string]bool{}
	total := 0
	for i, d := range defs {
		key := keys[i]
		want, ok := ref[key]
		if !ok {
			t.Errorf("%s: item %s not in rustc output", path, key)
			continue
		}
		used[key] = true
		got := ownerExprsInPrintOrder(c.tcx, d)
		total += len(got)
		n := min(len(got), len(want))
		for j := range n {
			e := got[j]
			if lit, ok := e.Kind.(*hir.ExprLit); ok && !strings.HasPrefix(want[j].Expr, "-") {
				// rustc re-renders literals (escapes, radix, `_`): only
				// plain decimal and simple literals are compared verbatim.
				if text := c.tcx.Sess().Sources.Text(lit.Lit.Span); text != want[j].Expr && text != "" && !rerenderedLiteral(text) {
					t.Errorf("%s: expression #%d at %s: literal %q, rustc printed %q", key, j, c.loc(e.Span), text, want[j].Expr)
					break
				}
			}
			if withTypes {
				if gt := c.exprTypeString(e); gt != want[j].Ty {
					t.Errorf("%s: expression #%d at %s (rustc: `%s`): type %s, rustc %s", key, j, c.loc(e.Span), want[j].Expr, gt, want[j].Ty)
				}
			}
		}
		if len(got) != len(want) {
			t.Errorf("%s: %d expressions, rustc printed %d", key, len(got), len(want))
		}
	}
	t.Logf("%s: compared %d items, %d expressions", path, len(defs), total)
	for k := range ref {
		if !used[k] {
			t.Errorf("%s: rustc item %s has no counterpart", path, k)
		}
	}
}

// rerenderedLiteral reports literal source text that rustc's HIR printer
// does not print verbatim: string-like literals with escapes and integers
// in another radix or with `_` separators.
func rerenderedLiteral(text string) bool {
	return strings.Contains(text, "\\") || strings.HasPrefix(text, "0x") || strings.HasPrefix(text, "0o") ||
		strings.HasPrefix(text, "0b") || strings.Contains(text, "_")
}
