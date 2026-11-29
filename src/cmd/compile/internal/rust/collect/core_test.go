package collect

// The rustc-validated item collection tests: every testdata/collect/*.rs
// case (prepended with prelude.rs) is compiled by the test front end and
// the results of generics_of, predicates_of and item_bounds for items
// marked `#[rustc_dump_generics]`, `#[rustc_dump_clauses]` and
// `#[rustc_dump_item_bounds]` are compared with what real rustc printed
// for the same source (the .stderr files written by regen.sh). Other
// queries are checked against `//~ KIND PATH: VALUE` comments.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

var (
	normBinder  = regexp.MustCompile(`^Binder \{ value: (.*), bound_vars: \[.*\] \}$`)
	normParamIx = regexp.MustCompile(`/#\d+`)
	normDefId   = regexp.MustCompile(`DefId\(\d+:\d+ ~ a\[[0-9a-f]+\]::([^)]*)\)`)
	normRigid   = regexp.MustCompile(`Alias\((No|Yes), `)
	normLtRef   = regexp.MustCompile(`&'(\{erased\}|\^\d+\.Named\([^)]*\)|\^\d+\.Anon|[A-Za-z_]+) `)
	normLtFirst = regexp.MustCompile(`<'(\{erased\}|\^\d+\.Named\([^)]*\)|\^\d+\.Anon|[A-Za-z_]+), `)
	normLtOnly  = regexp.MustCompile(`<'(\{erased\}|\^\d+\.Named\([^)]*\)|\^\d+\.Anon|[A-Za-z_]+)>`)
	normLtLater = regexp.MustCompile(`, '(\{erased\}|\^\d+\.Named\([^)]*\)|\^\d+\.Anon|[A-Za-z_]+)`)
	normLtPlus  = regexp.MustCompile(` \+ '(\{erased\}|\^\d+\.Named\([^)]*\)|\^\d+\.Anon|[A-Za-z_]+)`)
	normCrate   = regexp.MustCompile(`(^|[^:\w])a::`)
	normDynSelf = regexp.MustCompile(`<\((dyn [^()]*(?:\([^()]*\)[^()]*)*)\) as `)
)

// norm brings rustc's and our printing to a common form: no binders, no
// parameter indices, no lifetimes, no crate prefix.
func norm(s string) string {
	s = strings.TrimSpace(s)
	s = normBinder.ReplaceAllString(s, "$1")
	s = normParamIx.ReplaceAllString(s, "")
	s = normDefId.ReplaceAllString(s, "$1")
	s = normRigid.ReplaceAllString(s, "Alias(")
	s = normLtRef.ReplaceAllString(s, "&")
	s = normLtFirst.ReplaceAllString(s, "<")
	s = normLtOnly.ReplaceAllString(s, "")
	s = normLtLater.ReplaceAllString(s, "")
	s = normLtPlus.ReplaceAllString(s, "")
	s = normCrate.ReplaceAllString(s, "$1")
	s = normDynSelf.ReplaceAllString(s, "<$1 as ")
	return s
}

// ---- rustc output ----

var (
	errLine     = regexp.MustCompile(`^error: (rustc_dump_\w+)`)
	locLine     = regexp.MustCompile(`^\s*--> [^:]+:(\d+):\d+`)
	noteLine    = regexp.MustCompile(`^\s*= note: (.*)$`)
	genParent   = regexp.MustCompile(`parent: (None|Some\(\s*(DefId\([^)]*\)),?\s*\))`)
	genHasSelf  = regexp.MustCompile(`has_self: (true|false)`)
	genParamDef = regexp.MustCompile(`name: "([^"]*)",\s*def_id: [^\n]*\n\s*index: \d+,\s*pure_wrt_drop: \w+,\s*kind: (Lifetime|Type \{\s*has_default: (\w+),\s*synthetic: (\w+),\s*\}|Const \{\s*has_default: (\w+),)`)
)

// rustcDumps parses rustc's stderr into "LINE kind" -> normalized lines.
func rustcDumps(t *testing.T, stderr string) map[string][]string {
	out := map[string][]string{}
	lines := strings.Split(stderr, "\n")
	for i := 0; i < len(lines); i++ {
		m := errLine.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		kind := strings.TrimPrefix(m[1], "rustc_dump_")
		j := i + 1
		for j < len(lines) && !strings.HasPrefix(lines[j], "error") && !strings.HasPrefix(lines[j], "warning") {
			j++
		}
		block := lines[i+1 : j]
		var line string
		for _, l := range block {
			if lm := locLine.FindStringSubmatch(l); lm != nil {
				line = lm[1]
				break
			}
		}
		key := line + " " + kind
		switch kind {
		case "generics":
			text := strings.Join(block, "\n")
			out[key] = []string{rustcGenerics(t, text)}
		default:
			vals := []string{}
			for _, l := range block {
				if nm := noteLine.FindStringSubmatch(l); nm != nil {
					v := norm(nm[1])
					if strings.HasPrefix(v, "OutlivesClause(") {
						continue
					}
					vals = append(vals, v)
				}
			}
			out[key] = vals
		}
		i = j - 1
	}
	return out
}

func rustcGenerics(t *testing.T, text string) string {
	parent := "none"
	if m := genParent.FindStringSubmatch(text); m != nil && m[1] != "None" {
		parent = norm(m[2])
	}
	hasSelf := genHasSelf.FindStringSubmatch(text)
	if hasSelf == nil {
		t.Fatalf("generics dump without has_self:\n%s", text)
	}
	var params []string
	lts := 0
	for _, m := range genParamDef.FindAllStringSubmatch(text, -1) {
		switch {
		case m[2] == "Lifetime":
			lts++
			continue
		case strings.HasPrefix(m[2], "Type"):
			params = append(params, fmtParam(m[1], false, m[3] == "true", m[4] == "true"))
		default:
			params = append(params, fmtParam(m[1], true, m[5] == "true", false))
		}
	}
	return fmtGenerics(parent, hasSelf[1] == "true", lts, params)
}

// fmtGenerics prints generics; lt=N counts erased early-bound lifetimes.
func fmtGenerics(parent string, hasSelf bool, lts int, params []string) string {
	l := ""
	if lts > 0 {
		l = fmt.Sprintf(" lt=%d", lts)
	}
	return fmt.Sprintf("parent=%s has_self=%v%s [%s]", parent, hasSelf, l, strings.Join(params, ", "))
}

func fmtParam(name string, isConst, hasDefault, synthetic bool) string {
	s := name
	if isConst {
		s = "const " + s
	}
	if hasDefault {
		s += "="
	}
	if synthetic {
		s += " (synthetic)"
	}
	return s
}

// ---- our output ----

func (p *rsProg) line(def base.DefId) string {
	sp := p.tcx.DefData(def).Span
	return fmt.Sprint(strings.Count(p.src[:sp.Lo-1], "\n") + 1)
}

func (p *rsProg) genericsStr(def base.DefId) string {
	g := p.tcx.GenericsOf(def)
	parent := "none"
	if g.Parent.IsValid() {
		parent = norm(p.tcx.DefPathDebugStr(g.Parent))
	}
	var params []string
	for _, gp := range g.OwnParams {
		params = append(params, fmtParam(gp.Name, gp.Kind == ty.ConstParamKind, gp.HasDefault, gp.Synthetic))
	}
	return fmtGenerics(parent, g.HasSelf, g.OwnLifetimes, params)
}

func (p *rsProg) clauseStr(pr *ty.Predicate) string {
	tcx := p.tcx
	switch pr.Kind() {
	case ty.PredTrait:
		tp := pr.Trait()
		pol := "Positive"
		if tp.Polarity == ty.Negative {
			pol = "Negative"
		}
		return norm(fmt.Sprintf("TraitClause(%s, polarity:%s)", ty.PrintTraitRef(tcx, tp.TraitRef), pol))
	case ty.PredProjection:
		pp := pr.Projection()
		kind := "ProjectionTy"
		if tcx.DefKind(pp.Alias.Def) == base.DefAssocConst {
			kind = "ProjectionConst"
		}
		term := ""
		if t := pp.Term.Ty(); t != nil {
			term = "Term::Ty(" + p.dbgTy(t) + ")"
		} else {
			term = "Term::Const(" + ty.PrintConst(tcx, pp.Term.Const()) + ")"
		}
		return norm(fmt.Sprintf("ProjectionClause(Alias { kind: %s { def_id: %s }, args: [%s], .. }, %s)", kind, tcx.DefPathDebugStr(pp.Alias.Def), p.dbgArgs(pp.Alias.Args), term))
	case ty.PredWellFormed:
		if t := pr.WellFormed().Ty(); t != nil {
			return norm("WellFormed(Term::Ty(" + p.dbgTy(t) + "))")
		}
	case ty.PredConstArgHasType:
		c, t := pr.ConstArgHasType()
		return norm(fmt.Sprintf("ConstArgHasType(%s, %s)", ty.PrintConst(tcx, c), p.dbgTy(t)))
	case ty.PredConstEvaluatable:
		return norm("ConstEvaluatable(" + p.dbgConst(pr.ConstEvaluatable()) + ")")
	}
	return norm(ty.PrintPredicate(tcx, pr))
}

func (p *rsProg) dbgArgs(args ty.GenericArgs) string {
	var parts []string
	for i := range args.Len() {
		a := args.At(i)
		if t := a.Ty(); t != nil {
			parts = append(parts, p.dbgTy(t))
		} else if c := a.Const(); c != nil {
			parts = append(parts, p.dbgConst(c))
		}
	}
	return strings.Join(parts, ", ")
}

// dbgConst prints c like rustc's Debug for Const: an unevaluated anonymous
// constant as AliasConst{..}, Display otherwise.
func (p *rsProg) dbgConst(c *ty.Const) string {
	if c.Kind() == ty.ConstUnevaluated {
		if u := c.Unevaluated(); p.tcx.DefKind(u.Def) == base.DefAnonConst {
			return fmt.Sprintf("AliasConst(No, Alias { kind: Anon { def_id: %s }, args: [%s], .. })", p.tcx.DefPathDebugStr(u.Def), p.dbgArgs(u.Args))
		}
	}
	return ty.PrintConst(p.tcx, c)
}

// dbgTy prints t like rustc's Debug for Ty (aliases as Alias{..}, ADT
// arguments in Debug form), Display otherwise.
func (p *rsProg) dbgTy(t *ty.Ty) string {
	switch t.Kind() {
	case ty.Adt:
		s := p.tcx.DefPathStr(t.AdtDef().Did)
		if a := p.dbgArgs(t.Args()); a != "" {
			s += "<" + a + ">"
		}
		return s
	case ty.Alias:
		a := t.Alias()
		kind := map[ty.AliasTyKind]string{ty.Projection: "Projection", ty.Opaque: "Opaque", ty.Inherent: "Inherent", ty.Free: "Free"}[t.AliasKind()]
		return fmt.Sprintf("Alias(No, Alias { kind: %s { def_id: %s }, args: [%s], .. })", kind, p.tcx.DefPathDebugStr(a.Def), p.dbgArgs(a.Args))
	case ty.Array:
		return "[" + p.dbgTy(t.Elem()) + "; " + p.dbgConst(t.ArrayLen()) + "]"
	case ty.Ref:
		pfx := "&"
		if t.Mutbl() == ty.Mut {
			pfx = "&mut "
		}
		return pfx + p.dbgTy(t.Elem())
	case ty.Tuple:
		var parts []string
		for _, e := range t.TupleFields().Slice() {
			parts = append(parts, p.dbgTy(e))
		}
		if len(parts) == 1 {
			return "(" + parts[0] + ",)"
		}
		return "(" + strings.Join(parts, ", ") + ")"
	}
	return ty.Print(p.tcx, t)
}

func (p *rsProg) ourDumps() map[string][]string {
	out := map[string][]string{}
	for _, d := range p.exprDefs {
		if HasAttr(p.attrs[d], "rustc_dump_generics") {
			out[p.line(d)+" generics"] = []string{p.genericsStr(d)}
		}
	}
	for _, it := range p.all {
		attrs := p.attrs[it.def]
		ln := p.line(it.def)
		if HasAttr(attrs, "rustc_dump_generics") {
			out[ln+" generics"] = []string{p.genericsStr(it.def)}
		}
		if HasAttr(attrs, "rustc_dump_clauses") {
			vals := []string{}
			for _, sp := range p.tcx.PredicatesOf(it.def).InstantiateIdentity(p.tcx) {
				vals = append(vals, p.clauseStr(sp.Pred))
			}
			out[ln+" clauses"] = vals
		}
		if HasAttr(attrs, "rustc_dump_item_bounds") {
			vals := []string{}
			for _, c := range p.tcx.ItemBounds(it.def).Slice() {
				vals = append(vals, p.clauseStr(c))
			}
			out[ln+" item_bounds"] = vals
		}
	}
	return out
}

// ---- hand-written expectations ----

var expectations atomic.Int64

var expectLine = regexp.MustCompile(`//~ (\w+) (\S+):\s?(.*)$`)

func (p *rsProg) defByPath(path string) (base.DefId, bool) {
	var found []base.DefId
	for i := range p.tcx.NumDefs(0) {
		d := base.DefId{Krate: 0, Index: base.DefIndex(i)}
		if norm(p.tcx.DefPathDebugStr(d)) == path {
			found = append(found, d)
		}
	}
	if len(found) != 1 {
		return base.NoDef, false
	}
	return found[0], true
}

func (p *rsProg) expectation(kind string, def base.DefId) string {
	tcx := p.tcx
	switch kind {
	case "type_of":
		return ty.Print(tcx, tcx.TypeOf(def))
	case "fn_sig":
		return ty.PrintFnSig(tcx, tcx.FnSig(def))
	case "generics":
		return p.genericsStr(def)
	case "predicates":
		var parts []string
		for _, sp := range tcx.PredicatesOf(def).InstantiateIdentity(tcx) {
			parts = append(parts, p.clauseStr(sp.Pred))
		}
		return strings.Join(parts, "; ")
	case "explicit_item_bounds":
		var parts []string
		for _, sp := range tcx.ExplicitItemBounds(def) {
			parts = append(parts, p.clauseStr(sp.Pred))
		}
		return strings.Join(parts, "; ")
	case "item_bounds":
		var parts []string
		for _, c := range tcx.ItemBounds(def).Slice() {
			parts = append(parts, p.clauseStr(c))
		}
		return strings.Join(parts, "; ")
	case "super":
		var parts []string
		for _, sp := range tcx.ExplicitSuperPredicatesOf(def) {
			parts = append(parts, p.clauseStr(sp.Pred))
		}
		return strings.Join(parts, "; ")
	case "adt":
		return p.adtStr(def)
	case "header":
		h := tcx.ImplTraitHeader(def)
		if h == nil {
			return "inherent"
		}
		return fmt.Sprintf("%s%s %s", h.Safety.PrefixStr(), polStr(h.Polarity), ty.PrintTraitRef(tcx, h.TraitRef))
	case "assoc":
		var parts []string
		for _, d := range tcx.AssociatedItemDefIds(def) {
			parts = append(parts, p.assocStr(d))
		}
		return strings.Join(parts, "; ")
	case "trait_def":
		td := tcx.TraitDef(def)
		return fmt.Sprintf("%sparen_sugar=%v auto=%v marker=%v fundamental=%v", td.Safety.PrefixStr(), td.ParenSugar, td.HasAutoImpl, td.IsMarker, td.IsFundamental)
	case "defaultness":
		return defaultnessStr(tcx.Defaultness(def))
	case "coroutine_kind":
		return fmt.Sprint(tcx.CoroutineKind(def))
	case "defined_by", "nested_bodies":
		ds := tcx.OpaqueTypesDefinedBy(def)
		if kind == "nested_bodies" {
			ds = tcx.NestedBodiesWithin(def)
		}
		var parts []string
		for _, d := range ds {
			parts = append(parts, norm(tcx.DefPathDebugStr(d)))
		}
		return strings.Join(parts, "; ")
	case "coerce_unsized":
		return fmt.Sprint(tcx.CoerceUnsizedInfo(def).Field)
	case "impl_ids":
		var parts []string
		m := tcx.ImplItemImplementorIds(def)
		for _, ti := range tcx.AssociatedItemDefIds(tcx.ImplTraitHeader(def).TraitRef.Def) {
			if ii, ok := m[ti]; ok {
				parts = append(parts, norm(tcx.DefPathDebugStr(ti))+"->"+norm(tcx.DefPathDebugStr(ii)))
			}
		}
		return strings.Join(parts, "; ")
	case "const_param_default":
		return ty.PrintConst(tcx, tcx.ConstParamDefault(def))
	}
	p.t.Fatalf("unknown expectation kind %s", kind)
	return ""
}

func (p *rsProg) assocStr(d base.DefId) string {
	ai := p.tcx.AssociatedItem(d)
	s := fmt.Sprintf("%s %s", [...]string{"const", "fn", "type"}[ai.Kind], ai.Name)
	if ai.HasSelf {
		s += " (method)"
	}
	if ai.TraitItem.IsValid() {
		s += " impls " + norm(p.tcx.DefPathDebugStr(ai.TraitItem))
	}
	if ai.RpititFn.IsValid() {
		s += fmt.Sprintf(" rpitit(%s", norm(p.tcx.DefPathDebugStr(ai.RpititFn)))
		if ai.RpititOpaque.IsValid() {
			s += " " + norm(p.tcx.DefPathDebugStr(ai.RpititOpaque))
		}
		s += ")"
	}
	return s
}

func (p *rsProg) adtStr(def base.DefId) string {
	tcx := p.tcx
	adt := tcx.AdtDef(def)
	var vs []string
	for _, v := range adt.Variants {
		var fs []string
		for _, f := range v.Fields {
			fs = append(fs, f.Name+": "+ty.Print(tcx, tcx.TypeOf(f.Did)))
		}
		d := ""
		switch v.Discr.Kind {
		case ty.DiscrExplicit:
			d = "=" + norm(tcx.DefPathDebugStr(v.Discr.Def))
		default:
			d = fmt.Sprintf("+%d", v.Discr.Offset)
		}
		vs = append(vs, fmt.Sprintf("%s%s(%s)", v.Name, d, strings.Join(fs, ", ")))
	}
	var flags []string
	for _, f := range []struct {
		f ty.AdtFlags
		n string
	}{{ty.AdtHasCtor, "ctor"}, {ty.AdtIsBox, "box"}, {ty.AdtIsPhantomData, "phantom"}, {ty.AdtIsFundamental, "fundamental"}, {ty.AdtIsManuallyDrop, "manually_drop"}, {ty.AdtIsUnsafeCell, "unsafe_cell"}, {ty.AdtIsVariantListNonExhaustive, "non_exhaustive"}} {
		if adt.Flags&f.f != 0 {
			flags = append(flags, f.n)
		}
	}
	r := adt.Repr
	repr := ""
	if r.HasInt {
		repr = fmt.Sprintf(" repr_int=%v", r.Int)
	}
	if r.Align != 0 || r.Pack != 0 || r.Flags != 0 {
		repr += fmt.Sprintf(" repr(align=%d pack=%d flags=%#x)", r.Align, r.Pack, r.Flags)
	}
	return fmt.Sprintf("%v [%s]%s {%s}", adt.Kind(), strings.Join(flags, " "), repr, strings.Join(vs, " | "))
}

func polStr(pol ty.ImplPolarity) string {
	return map[ty.ImplPolarity]string{ty.ImplPositive: "positive", ty.ImplNegative: "negative"}[pol]
}

func defaultnessStr(d ty.Defaultness) string {
	switch {
	case !d.Default:
		return "final"
	case d.HasValue:
		return "default(has_value)"
	}
	return "default"
}

func TestCollectCases(t *testing.T) {
	dir := filepath.Join("testdata", "collect")
	prelude, err := os.ReadFile(filepath.Join(dir, "prelude.rs"))
	if err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.rs"))
	n := 0
	for _, f := range files {
		if filepath.Base(f) == "prelude.rs" {
			continue
		}
		name := strings.TrimSuffix(filepath.Base(f), ".rs")
		t.Run(name, func(t *testing.T) {
			body, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			src := caseSource(string(prelude), string(body))
			p := newRsProg(t, src)
			var stderr []byte
			if !strings.HasPrefix(string(body), "// rustc: skip") {
				stderr, err = os.ReadFile(strings.TrimSuffix(f, ".rs") + ".stderr")
				if err != nil {
					t.Fatal(err)
				}
			}
			want := rustcDumps(t, string(stderr))
			got := p.ourDumps()
			keys := map[string]bool{}
			for k := range want {
				keys[k] = true
			}
			for k := range got {
				keys[k] = true
			}
			sorted := make([]string, 0, len(keys))
			for k := range keys {
				sorted = append(sorted, k)
			}
			slices.Sort(sorted)
			for _, k := range sorted {
				w, okW := want[k]
				g, okG := got[k]
				switch {
				case !okW:
					t.Errorf("%s: rustc printed nothing; we have %q", k, g)
				case !okG:
					t.Errorf("%s: rustc printed %q; we have nothing", k, w)
				case !slices.Equal(w, g):
					t.Errorf("%s:\nrustc: %s\nours:  %s", k, strings.Join(w, "\n       "), strings.Join(g, "\n       "))
				}
			}
			for i, l := range strings.Split(src, "\n") {
				m := expectLine.FindStringSubmatch(l)
				if m == nil {
					continue
				}
				expectations.Add(1)
				def, ok := p.defByPath(m[2])
				if !ok {
					t.Errorf("line %d: no unique definition %s", i+1, m[2])
					continue
				}
				got := norm(p.expectation(m[1], def))
				if got != norm(m[3]) {
					t.Errorf("line %d: %s %s:\nwant: %s\ngot:  %s", i+1, m[1], m[2], norm(m[3]), got)
				}
			}
			if os.Getenv("COLLECT_DUMP_DEFS") != "" {
				for i := range p.tcx.NumDefs(0) {
					d := base.DefId{Krate: 0, Index: base.DefIndex(i)}
					t.Logf("%v %s", p.tcx.DefKind(d), norm(p.tcx.DefPathDebugStr(d)))
				}
			}
		})
		n++
	}
	if n == 0 {
		t.Fatal("no cases")
	}
	t.Logf("%d cases, %d expectations", n, expectations.Load())
}

// caseSource builds the crate compiled for a case: the case's crate
// attribute lines (`#![...]`, e.g. a case-specific feature gate) first, then
// prelude.rs, then the rest of the case, exactly as regen.sh does.
func caseSource(prelude, body string) string {
	var attrs, rest strings.Builder
	for _, l := range strings.SplitAfter(body, "\n") {
		if strings.HasPrefix(l, "#![") {
			attrs.WriteString(l)
		} else {
			rest.WriteString(l)
		}
	}
	return attrs.String() + prelude + rest.String()
}

var _ = middle.New

// summarize runs the signature queries valid for each local definition and
// returns their printed results keyed by definition path. order permutes
// the definitions (each goroutine of TestCollectParallel uses its own).
func (p *rsProg) summarize(order func(i, n int) int) map[string]string {
	tcx := p.tcx
	n := tcx.NumDefs(0)
	out := map[string]string{}
	for i := range n {
		d := base.DefId{Krate: 0, Index: base.DefIndex(order(i, n))}
		var parts []string
		k := tcx.DefKind(d)
		trait := false
		if k == base.DefAssocTy || k == base.DefAssocFn || k == base.DefAssocConst {
			trait = tcx.DefKind(tcx.Parent(d)) == base.DefTrait
		}
		switch k {
		case base.DefStruct, base.DefEnum, base.DefUnion, base.DefTrait, base.DefTraitAlias, base.DefImpl,
			base.DefFn, base.DefAssocFn, base.DefAssocTy, base.DefAssocConst, base.DefTyAlias, base.DefConst, base.DefOpaqueTy:
			parts = append(parts, p.genericsStr(d), p.expectation("predicates", d))
		}
		switch k {
		case base.DefStruct, base.DefEnum, base.DefUnion, base.DefFn, base.DefConst, base.DefStatic, base.DefTyAlias, base.DefField, base.DefCtor, base.DefImpl, base.DefForeignTy:
			parts = append(parts, ty.Print(tcx, tcx.TypeOf(d)))
		case base.DefAssocFn, base.DefAssocConst:
			parts = append(parts, ty.Print(tcx, tcx.TypeOf(d)))
		case base.DefAssocTy:
			if !trait {
				parts = append(parts, ty.Print(tcx, tcx.TypeOf(d)))
			}
		}
		switch k {
		case base.DefFn, base.DefAssocFn:
			parts = append(parts, ty.PrintFnSig(tcx, tcx.FnSig(d)))
		case base.DefStruct, base.DefEnum, base.DefUnion:
			parts = append(parts, p.adtStr(d))
		case base.DefImpl:
			parts = append(parts, p.expectation("header", d))
			if tcx.ImplTraitHeader(d) != nil {
				parts = append(parts, p.expectation("assoc", d))
			}
		case base.DefTrait:
			parts = append(parts, p.expectation("assoc", d), p.expectation("super", d))
		}
		if k == base.DefAssocTy && trait {
			parts = append(parts, p.expectation("item_bounds", d))
		}
		if len(parts) > 0 {
			out[norm(tcx.DefPathDebugStr(d))] = strings.Join(parts, " | ")
		}
	}
	return out
}

// TestCollectParallel runs every query of every case from many goroutines
// at once (each starting at a different definition, so the lazily created
// RPITIT definitions and the memoized queries race) and checks the results
// equal a sequential run.
func TestCollectParallel(t *testing.T) {
	dir := filepath.Join("testdata", "collect")
	prelude, err := os.ReadFile(filepath.Join(dir, "prelude.rs"))
	if err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.rs"))
	for _, f := range files {
		if filepath.Base(f) == "prelude.rs" {
			continue
		}
		body, _ := os.ReadFile(f)
		src := caseSource(string(prelude), string(body))
		t.Run(strings.TrimSuffix(filepath.Base(f), ".rs"), func(t *testing.T) {
			want := newRsProg(t, src).summarize(func(i, n int) int { return i })
			p := newRsProg(t, src)
			const workers = 8
			results := make([]map[string]string, workers)
			done := make(chan struct{})
			for w := range workers {
				go func() {
					defer func() { done <- struct{}{} }()
					q := *p
					q.tcx = p.tcx.Fork() // one handle per goroutine
					results[w] = q.summarize(func(i, n int) int {
						if w%2 == 1 {
							i = n - 1 - i
						}
						return (i + w*37) % n
					})
				}()
			}
			for range workers {
				<-done
			}
			for w, got := range results {
				for k, v := range want {
					if got[k] != v {
						t.Errorf("worker %d: %s:\nsequential: %s\nparallel:   %s", w, k, v, got[k])
					}
				}
			}
		})
	}
}

// TestTaitHiddenTypeFromDefineOpaque checks type_of of a TAIT reads the
// hidden type from the typeck results of a `#[define_opaque]` fn; the
// attribute itself is gone after parsing (only the lowered path list in
// the attribute map remains), as with real lowering.
func TestTaitHiddenTypeFromDefineOpaque(t *testing.T) {
	prelude, err := os.ReadFile(filepath.Join("testdata", "collect", "prelude.rs"))
	if err != nil {
		t.Fatal(err)
	}
	p := newRsProg(t, string(prelude)+`
pub type Tait = impl Debug;
#[define_opaque(Tait)]
pub fn make() -> Tait {
    1u8
}
`)
	tcx := p.tcx
	opaque, ok := p.defByPath("Tait::{opaque#0}")
	mk, ok2 := p.defByPath("make")
	if !ok || !ok2 {
		t.Fatal("missing definitions")
	}
	if HasAttr(tcx.Attrs(mk), "define_opaque") {
		t.Fatal("test front end kept #[define_opaque] as an attribute")
	}
	middle.TypeckRootQuery.ProvideFor(tcx, func(_ *middle.Ctxt, d base.DefId) *ty.TypeckResults {
		r := ty.NewTypeckResults(d)
		if d == mk {
			r.AddHiddenType(ty.OpaqueHiddenType{Def: opaque, Ty: ty.Types.U8})
		}
		return r
	})
	// The facts typeck extracts from those results (no facts cache here).
	middle.TypeckFactsQuery.ProvideFor(tcx, func(tcx *middle.Ctxt, d base.DefId) *middle.TypeckFacts {
		f := &middle.TypeckFacts{}
		for _, h := range tcx.Typeck(d).HiddenTypes {
			f.HiddenTypes = append(f.HiddenTypes, middle.DefType{Def: h.Def, Ty: h.Ty})
		}
		return f
	})
	if got := tcx.TypeOf(opaque); got != ty.Types.U8 {
		t.Errorf("type_of(Tait::{opaque#0}) = %v, want u8", ty.Print(tcx, got))
	}
}
