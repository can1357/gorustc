// Codecgen generates the MIR body codec of package mir (codec_gen.go)
// from the type declarations of the package.
//
// It reads every non-test Go file of the mir package with go/ast, starts
// from Body and follows field types through structs, pointers, slices, the
// sum interfaces (an interface with an unexported marker method `isX()`;
// its variants are the pointer types with that method) and generic structs
// with one type parameter (Spanned[T]). Every field of every reachable
// struct is encoded; a field type the generator does not know is an error,
// so a new field can never be silently skipped. Leaf types that need
// context (spans, DefIds, ty values, places, allocations) are encoded by
// hand-written methods of the codec (codec.go), listed in leaves.
//
// Usage (from package mir, via go:generate):
//
//	go run ./internal/codecgen            # rewrite codec_gen.go
//	go run ./internal/codecgen -check     # exit 1 if codec_gen.go is stale
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

func main() {
	dir := flag.String("dir", ".", "directory of package mir")
	check := flag.Bool("check", false, "compare with the existing output instead of writing it")
	flag.Parse()
	src, err := Generate(*dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "codecgen:", err)
		os.Exit(2)
	}
	path := filepath.Join(*dir, OutputName)
	if *check {
		old, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(old, src) {
			fmt.Fprintf(os.Stderr, "codecgen: %s is stale; run go generate in package mir\n", path)
			os.Exit(1)
		}
		return
	}
	if err := os.WriteFile(path, src, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "codecgen:", err)
		os.Exit(2)
	}
}

// OutputName is the generated file; it is never read as input.
const OutputName = "codec_gen.go"

// roots are the types the hand-written part of the codec encodes
// directly.
var roots = []string{"Body", "BasicBlockData"}

// slabRoots are slice elements the hand-written part allocates from the
// generated slabs.
var slabRoots = []string{"BasicBlockData"}

// leaves maps types to the suffix of the hand-written methods that encode
// them: enc_<suffix>(v T) and dec_<suffix>() T.
var leaves = map[string]string{
	"base.Span":                  "span",
	"base.DefId":                 "defId",
	"base.Uint128":               "u128",
	"*ty.Ty":                     "ty",
	"*ty.Const":                  "tyConst",
	"ty.GenericArgs":             "args",
	"ty.Instance":                "instance",
	"ty.InstanceKind":            "instanceKind",
	"ty.CoroutineKind":           "coroutineKind",
	"ty.ScalarInt":               "scalarInt",
	"ty.PointerCoercion":         "pointerCoercion",
	"hir.InlineAsmTemplatePiece": "asmTemplatePiece",
	"hir.InlineAsmRegOrRegClass": "asmReg",
	"Place":                      "place",
	"BasicBlocks":                "basicBlocks",
	"AllocId":                    "allocId",
	"CtfeProvenance":             "prov",
	"*BitMatrix":                 "bitMatrix",
}

// externalBasics are named integer types of other packages, encoded as
// their underlying type.
var externalBasics = map[string]string{
	"ty.Mutability":        "uint8",
	"hir.InlineAsmOptions": "uint16",
}

type structInfo struct {
	name       string
	typeParams []string
	fields     []fieldInfo
}

type fieldInfo struct {
	name string
	typ  ast.Expr
	pos  token.Position
}

type ifaceInfo struct {
	name   string
	marker string
	impls  []string // sorted
}

type model struct {
	structs map[string]*structInfo
	basics  map[string]string // local named type -> underlying basic type
	ifaces  map[string]*ifaceInfo
}

// tkind is the kind of a resolved type.
type tkind int

const (
	kBasic  tkind = iota // bool, ints, string (basic is the underlying)
	kStruct              // local struct (possibly an instantiated generic)
	kPtr                 // pointer to a local struct
	kSlice               // slice
	kIface               // sum interface
	kLeaf                // hand-written leaf (basic is the method suffix)
)

type typ struct {
	kind  tkind
	gotyp string // Go type expression in generated code
	basic string // kBasic: underlying basic type; kLeaf: method suffix
	elem  *typ   // kPtr, kSlice
	st    *structInfo
	subst map[string]string // type parameter -> Go type, for generic structs
	iface *ifaceInfo
	id    string // identifier suffix of the generated functions
}

// Generate returns the formatted source of codec_gen.go for the mir
// package in dir.
func Generate(dir string) ([]byte, error) {
	m, err := load(dir)
	if err != nil {
		return nil, err
	}
	g := &gen{m: m, types: map[string]*typ{}, slabIdx: map[string]int{}}
	if err := g.run(); err != nil {
		return nil, err
	}
	src, err := format.Source(g.out.Bytes())
	if err != nil {
		return nil, fmt.Errorf("formatting generated code: %v\n%s", err, g.out.Bytes())
	}
	return src, nil
}

func load(dir string) (*model, error) {
	fset := token.NewFileSet()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	m := &model{structs: map[string]*structInfo{}, basics: map[string]string{}, ifaces: map[string]*ifaceInfo{}}
	markerOf := map[string]string{}  // marker method -> interface
	implsOf := map[string][]string{} // marker method -> receiver types
	for _, e := range entries {
		n := e.Name()
		if !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") || n == OutputName {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, n), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		if f.Name.Name != "mir" {
			continue
		}
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.GenDecl:
				if d.Tok != token.TYPE {
					continue
				}
				for _, s := range d.Specs {
					ts := s.(*ast.TypeSpec)
					switch t := ts.Type.(type) {
					case *ast.StructType:
						si := &structInfo{name: ts.Name.Name}
						if ts.TypeParams != nil {
							for _, p := range ts.TypeParams.List {
								for _, n := range p.Names {
									si.typeParams = append(si.typeParams, n.Name)
								}
							}
						}
						for _, fl := range t.Fields.List {
							if len(fl.Names) == 0 {
								si.fields = append(si.fields, fieldInfo{name: types.ExprString(fl.Type), typ: fl.Type, pos: fset.Position(fl.Pos())})
								continue
							}
							for _, n := range fl.Names {
								si.fields = append(si.fields, fieldInfo{name: n.Name, typ: fl.Type, pos: fset.Position(n.Pos())})
							}
						}
						m.structs[si.name] = si
					case *ast.InterfaceType:
						ii := &ifaceInfo{name: ts.Name.Name}
						for _, mt := range t.Methods.List {
							for _, n := range mt.Names {
								if strings.HasPrefix(n.Name, "is") && !ast.IsExported(n.Name) {
									ii.marker = n.Name
								}
							}
						}
						if ii.marker != "" {
							m.ifaces[ii.name] = ii
							markerOf[ii.marker] = ii.name
						}
					case *ast.Ident:
						m.basics[ts.Name.Name] = t.Name
					}
				}
			case *ast.FuncDecl:
				if d.Recv == nil || len(d.Recv.List) != 1 || d.Type.Params.NumFields() != 0 || d.Type.Results != nil {
					continue
				}
				star, ok := d.Recv.List[0].Type.(*ast.StarExpr)
				if !ok {
					continue
				}
				id, ok := star.X.(*ast.Ident)
				if !ok {
					continue
				}
				implsOf[d.Name.Name] = append(implsOf[d.Name.Name], id.Name)
			}
		}
	}
	// Resolve named basics through chains of local named types.
	for n, u := range m.basics {
		for range 10 {
			next, ok := m.basics[u]
			if !ok {
				break
			}
			u = next
		}
		m.basics[n] = u
	}
	for marker, iface := range markerOf {
		impls := implsOf[marker]
		sort.Strings(impls)
		m.ifaces[iface].impls = impls
	}
	return m, nil
}

type gen struct {
	m     *model
	out   bytes.Buffer
	types map[string]*typ // by gotyp
	order []*typ          // types needing generated functions
	// slabs: element types allocated in per-body slabs (pointer targets,
	// interface variants and slice elements), by gotyp.
	slabIdx map[string]int
	slabs   []*typ
	schema  strings.Builder
	errs    []string
	pending []*typ
}

func (g *gen) errorf(pos token.Position, format string, args ...any) {
	g.errs = append(g.errs, fmt.Sprintf("%s: %s", pos, fmt.Sprintf(format, args...)))
}

var basicKinds = map[string]bool{
	"bool": true, "string": true, "int": true, "int8": true, "int16": true, "int32": true, "int64": true,
	"uint": true, "uint8": true, "uint16": true, "uint32": true, "uint64": true, "byte": true, "rune": true,
}

func sanitize(s string) string {
	r := strings.NewReplacer("*", "P", "[]", "S", ".", "_", "[", "_", "]", "")
	return r.Replace(s)
}

// resolve turns a field type expression into a typ; subst maps type
// parameters of the enclosing generic struct.
func (g *gen) resolve(e ast.Expr, subst map[string]string, pos token.Position) *typ {
	switch e := e.(type) {
	case *ast.Ident:
		if s, ok := subst[e.Name]; ok {
			return g.resolveString(s, pos)
		}
		return g.named(e.Name, pos)
	case *ast.SelectorExpr:
		return g.external(types.ExprString(e), pos)
	case *ast.StarExpr:
		name := "*" + types.ExprString(e.X)
		if suf, ok := leaves[name]; ok {
			return g.intern(&typ{kind: kLeaf, gotyp: name, basic: suf})
		}
		elem := g.resolve(e.X, subst, pos)
		if elem == nil {
			return nil
		}
		if elem.kind != kStruct {
			g.errorf(pos, "unsupported pointer type %s", name)
			return nil
		}
		t := g.intern(&typ{kind: kPtr, gotyp: "*" + elem.gotyp, elem: elem})
		g.slab(elem)
		return t
	case *ast.ArrayType:
		if e.Len != nil {
			g.errorf(pos, "unsupported array type %s", types.ExprString(e))
			return nil
		}
		elem := g.resolve(e.Elt, subst, pos)
		if elem == nil {
			return nil
		}
		t := g.intern(&typ{kind: kSlice, gotyp: "[]" + elem.gotyp, elem: elem})
		g.slab(elem)
		return t
	case *ast.IndexExpr:
		base, ok := e.X.(*ast.Ident)
		si := g.m.structs[types.ExprString(e.X)]
		if !ok || si == nil || len(si.typeParams) != 1 {
			g.errorf(pos, "unsupported generic type %s", types.ExprString(e))
			return nil
		}
		arg := g.resolve(e.Index, subst, pos)
		if arg == nil {
			return nil
		}
		gotyp := base.Name + "[" + arg.gotyp + "]"
		if t := g.types[gotyp]; t != nil {
			return t
		}
		return g.intern(&typ{kind: kStruct, gotyp: gotyp, st: si, subst: map[string]string{si.typeParams[0]: arg.gotyp}})
	}
	g.errorf(pos, "unsupported field type %s", types.ExprString(e))
	return nil
}

// resolveString resolves a type argument recorded as a Go type string.
func (g *gen) resolveString(s string, pos token.Position) *typ {
	if t := g.types[s]; t != nil {
		return t
	}
	e, err := parser.ParseExpr(s)
	if err != nil {
		g.errorf(pos, "bad type argument %s", s)
		return nil
	}
	return g.resolve(e, nil, pos)
}

func (g *gen) external(name string, pos token.Position) *typ {
	if suf, ok := leaves[name]; ok {
		return g.intern(&typ{kind: kLeaf, gotyp: name, basic: suf})
	}
	if u, ok := externalBasics[name]; ok {
		return g.intern(&typ{kind: kBasic, gotyp: name, basic: u})
	}
	g.errorf(pos, "unsupported external type %s", name)
	return nil
}

func (g *gen) named(name string, pos token.Position) *typ {
	if t := g.types[name]; t != nil {
		return t
	}
	if suf, ok := leaves[name]; ok {
		return g.intern(&typ{kind: kLeaf, gotyp: name, basic: suf})
	}
	if basicKinds[name] {
		return g.intern(&typ{kind: kBasic, gotyp: name, basic: name})
	}
	if u, ok := g.m.basics[name]; ok {
		if !basicKinds[u] {
			g.errorf(pos, "named type %s has unsupported underlying type %s", name, u)
			return nil
		}
		return g.intern(&typ{kind: kBasic, gotyp: name, basic: u})
	}
	if si := g.m.structs[name]; si != nil {
		if len(si.typeParams) != 0 {
			g.errorf(pos, "generic struct %s used without type arguments", name)
			return nil
		}
		for _, f := range si.fields {
			if !ast.IsExported(f.name) {
				g.errorf(f.pos, "struct %s has unexported field %s: make %s a leaf", name, f.name, name)
				return nil
			}
		}
		return g.intern(&typ{kind: kStruct, gotyp: name, st: si})
	}
	if ii := g.m.ifaces[name]; ii != nil {
		t := g.intern(&typ{kind: kIface, gotyp: name, iface: ii})
		for _, impl := range ii.impls {
			it := g.named(impl, pos)
			if it == nil || it.kind != kStruct {
				g.errorf(pos, "variant %s of %s is not a struct", impl, name)
				continue
			}
			g.slab(it)
		}
		return t
	}
	g.errorf(pos, "unknown type %s", name)
	return nil
}

func (g *gen) intern(t *typ) *typ {
	if old := g.types[t.gotyp]; old != nil {
		return old
	}
	t.id = sanitize(t.gotyp)
	g.types[t.gotyp] = t
	switch t.kind {
	case kStruct, kIface:
		g.order = append(g.order, t)
		g.pending = append(g.pending, t)
	}
	return t
}

func (g *gen) slab(t *typ) {
	if _, ok := g.slabIdx[t.gotyp]; ok {
		return
	}
	g.slabIdx[t.gotyp] = len(g.slabs)
	g.slabs = append(g.slabs, t)
}

// fieldTypes resolves the fields of a struct type.
func (g *gen) fieldTypes(t *typ) []*typ {
	var fts []*typ
	for _, f := range t.st.fields {
		fts = append(fts, g.resolve(f.typ, t.subst, f.pos))
	}
	return fts
}

func (g *gen) run() error {
	rootPos := token.Position{Filename: "codecgen roots"}
	for _, r := range roots {
		g.named(r, rootPos)
	}
	for _, r := range slabRoots {
		if t := g.named(r, rootPos); t != nil {
			g.slab(t)
		}
	}
	fields := map[*typ][]*typ{}
	for len(g.pending) > 0 {
		t := g.pending[0]
		g.pending = g.pending[1:]
		if t.kind == kStruct {
			fields[t] = g.fieldTypes(t)
		}
	}
	if len(g.errs) > 0 {
		sort.Strings(g.errs)
		return fmt.Errorf("%s", strings.Join(g.errs, "\n"))
	}
	sort.Slice(g.order, func(i, j int) bool { return g.order[i].gotyp < g.order[j].gotyp })
	sort.Slice(g.slabs, func(i, j int) bool { return g.slabs[i].gotyp < g.slabs[j].gotyp })
	for i, s := range g.slabs {
		g.slabIdx[s.gotyp] = i
	}

	// The schema: every encoded type with its fields, in order.
	for _, t := range g.order {
		switch t.kind {
		case kStruct:
			fmt.Fprintf(&g.schema, "struct %s {", t.gotyp)
			for i, f := range t.st.fields {
				fmt.Fprintf(&g.schema, " %s %s;", f.name, fields[t][i].gotyp)
			}
			g.schema.WriteString(" }\n")
		case kIface:
			fmt.Fprintf(&g.schema, "iface %s = %s\n", t.gotyp, strings.Join(t.iface.impls, " | "))
		}
	}
	for _, s := range g.slabs {
		fmt.Fprintf(&g.schema, "slab %s\n", s.gotyp)
	}
	sum := sha256.Sum256([]byte(g.schema.String()))

	w := &g.out
	fmt.Fprintf(w, "// Code generated by codecgen (cmd/compile/internal/rust/mir/internal/codecgen); DO NOT EDIT.\n\n")
	fmt.Fprintf(w, "package mir\n\nimport (\n\t\"cmd/compile/internal/rust/base\"\n\t\"cmd/compile/internal/rust/hir\"\n\t\"cmd/compile/internal/rust/ty\"\n)\n\n")
	fmt.Fprintf(w, "// CodecSchema identifies the encoded MIR schema (every encoded type and field, in order). It changes whenever a field is added, removed, retyped or reordered; stored MIR is rejected on mismatch.\n")
	fmt.Fprintf(w, "const CodecSchema = %q\n\n", hex.EncodeToString(sum[:16]))
	fmt.Fprintf(w, "var (\n\t_ hir.InlineAsmOptions\n\t_ ty.Mutability\n)\n\n")

	fmt.Fprintf(w, "// numSlabKinds is the number of per-body allocation slabs.\nconst numSlabKinds = %d\n\n", len(g.slabs))
	fmt.Fprintf(w, "// Slab kinds used by the hand-written part of the codec.\nconst (\n")
	for _, r := range slabRoots {
		fmt.Fprintf(w, "\tslab%s = %d\n", r, g.slabIdx[r])
	}
	fmt.Fprintf(w, ")\n\n")
	fmt.Fprintf(w, "// bodySlabs holds the decoder's per-body allocation slabs, one per pointer-target, interface-variant or slice-element type.\ntype bodySlabs struct {\n")
	for _, s := range g.slabs {
		fmt.Fprintf(w, "\ts_%s []%s\n", s.id, s.gotyp)
	}
	fmt.Fprintf(w, "}\n\n")
	fmt.Fprintf(w, "func (d *bodyDec) allocSlab(k, n int) {\n\tswitch k {\n")
	for i, s := range g.slabs {
		fmt.Fprintf(w, "\tcase %d:\n\t\td.s_%s = make([]%s, n)\n", i, s.id, s.gotyp)
	}
	fmt.Fprintf(w, "\tdefault:\n\t\td.corrupt(\"bad slab kind\")\n\t}\n}\n\n")
	for _, t := range g.order {
		switch t.kind {
		case kStruct:
			g.genStruct(t, fields[t])
		case kIface:
			g.genIface(t)
		}
	}
	return nil
}

func (g *gen) genStruct(t *typ, fts []*typ) {
	w := &g.out
	fmt.Fprintf(w, "func (e *bodyEnc) enc_%s(v *%s) {\n", t.id, t.gotyp)
	for i, f := range t.st.fields {
		g.encode(fts[i], "v."+f.name, 1)
	}
	fmt.Fprintf(w, "}\n\n")
	fmt.Fprintf(w, "func (d *bodyDec) dec_%s(v *%s) {\n", t.id, t.gotyp)
	for i, f := range t.st.fields {
		g.decode(fts[i], "v."+f.name, 1)
	}
	fmt.Fprintf(w, "}\n\n")
}

func (g *gen) genIface(t *typ) {
	w := &g.out
	fmt.Fprintf(w, "func (e *bodyEnc) enc_%s(v %s) {\n\tswitch x := v.(type) {\n\tcase nil:\n\t\te.w.Byte(0)\n", t.id, t.gotyp)
	for i, impl := range t.iface.impls {
		it := g.types[impl]
		fmt.Fprintf(w, "\tcase *%s:\n\t\te.w.Uvarint(%d)\n\t\te.cnt[%d]++\n\t\te.enc_%s(x)\n", impl, i+1, g.slabIdx[impl], it.id)
	}
	fmt.Fprintf(w, "\tdefault:\n\t\tbase.Bugf(\"mir codec: unknown %s variant %%T\", v)\n\t}\n}\n\n", t.gotyp)
	fmt.Fprintf(w, "func (d *bodyDec) dec_%s() %s {\n\tswitch d.r.Uvarint() {\n\tcase 0:\n\t\treturn nil\n", t.id, t.gotyp)
	for i, impl := range t.iface.impls {
		it := g.types[impl]
		fmt.Fprintf(w, "\tcase %d:\n\t\tp := slabNew(d, &d.s_%s)\n\t\td.dec_%s(p)\n\t\treturn p\n", i+1, it.id, it.id)
	}
	fmt.Fprintf(w, "\t}\n\td.corrupt(\"bad %s tag\")\n\treturn nil\n}\n\n", t.gotyp)
}

func indent(n int) string { return strings.Repeat("\t", n) }

func (g *gen) encode(t *typ, v string, depth int) {
	w := &g.out
	in := indent(depth)
	switch t.kind {
	case kBasic:
		switch t.basic {
		case "bool":
			fmt.Fprintf(w, "%se.w.Bool(%s)\n", in, v)
		case "string":
			fmt.Fprintf(w, "%se.h.EncodeSymbol(e.w, %s)\n", in, v)
		case "int", "int8", "int16", "int32", "int64", "rune":
			fmt.Fprintf(w, "%se.w.Varint(int64(%s))\n", in, v)
		case "uint8", "byte":
			fmt.Fprintf(w, "%se.w.Byte(byte(%s))\n", in, v)
		default:
			fmt.Fprintf(w, "%se.w.Uvarint(uint64(%s))\n", in, v)
		}
	case kLeaf:
		fmt.Fprintf(w, "%se.enc_%s(%s)\n", in, t.basic, v)
	case kStruct:
		fmt.Fprintf(w, "%se.enc_%s(&%s)\n", in, t.id, v)
	case kIface:
		fmt.Fprintf(w, "%se.enc_%s(%s)\n", in, t.id, v)
	case kPtr:
		fmt.Fprintf(w, "%sif %s == nil {\n%s\te.w.Byte(0)\n%s} else {\n%s\te.w.Byte(1)\n%s\te.cnt[%d]++\n%s\te.enc_%s(%s)\n%s}\n",
			in, v, in, in, in, in, g.slabIdx[t.elem.gotyp], in, t.elem.id, v, in)
	case kSlice:
		iv := fmt.Sprintf("i%d", depth)
		fmt.Fprintf(w, "%sif %s == nil {\n%s\te.w.Byte(0)\n%s} else {\n%s\te.w.Int(len(%s) + 1)\n%s\te.cnt[%d] += len(%s)\n%s\tfor %s := range %s {\n",
			in, v, in, in, in, v, in, g.slabIdx[t.elem.gotyp], v, in, iv, v)
		g.encode(t.elem, fmt.Sprintf("%s[%s]", v, iv), depth+2)
		fmt.Fprintf(w, "%s\t}\n%s}\n", in, in)
	}
}

func (g *gen) decode(t *typ, dst string, depth int) {
	w := &g.out
	in := indent(depth)
	switch t.kind {
	case kBasic:
		switch t.basic {
		case "bool":
			fmt.Fprintf(w, "%s%s = %s(d.r.Bool())\n", in, dst, t.gotyp)
		case "string":
			fmt.Fprintf(w, "%s%s = %s(d.h.DecodeSymbol(d.r))\n", in, dst, t.gotyp)
		case "int", "int8", "int16", "int32", "int64", "rune":
			fmt.Fprintf(w, "%s%s = %s(d.r.Varint())\n", in, dst, t.gotyp)
		case "uint8", "byte":
			fmt.Fprintf(w, "%s%s = %s(d.r.Byte())\n", in, dst, t.gotyp)
		default:
			fmt.Fprintf(w, "%s%s = %s(d.r.Uvarint())\n", in, dst, t.gotyp)
		}
	case kLeaf:
		fmt.Fprintf(w, "%s%s = d.dec_%s()\n", in, dst, t.basic)
	case kStruct:
		fmt.Fprintf(w, "%sd.dec_%s(&%s)\n", in, t.id, dst)
	case kIface:
		fmt.Fprintf(w, "%s%s = d.dec_%s()\n", in, dst, t.id)
	case kPtr:
		fmt.Fprintf(w, "%sif d.r.Byte() != 0 {\n%s\tp := slabNew(d, &d.s_%s)\n%s\td.dec_%s(p)\n%s\t%s = p\n%s}\n",
			in, in, t.elem.id, in, t.elem.id, in, dst, in)
	case kSlice:
		sv, iv := fmt.Sprintf("s%d", depth), fmt.Sprintf("i%d", depth)
		fmt.Fprintf(w, "%sif n := d.r.Int(); n != 0 {\n%s\t%s := slabSlice(d, &d.s_%s, n-1)\n%s\tfor %s := range %s {\n", in, in, sv, t.elem.id, in, iv, sv)
		g.decode(t.elem, fmt.Sprintf("%s[%s]", sv, iv), depth+2)
		fmt.Fprintf(w, "%s\t}\n%s\t%s = %s\n%s}\n", in, in, dst, sv, in)
	}
}
