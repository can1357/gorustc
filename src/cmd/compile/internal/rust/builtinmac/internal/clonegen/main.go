//go:build ignore

// Clonegen generates builtinmac/clone_gen.go: reflection-free deep-copy
// functions for the AST of package cmd/compile/internal/rust/syntax (the
// equivalent of rustc's `.clone()` on AST nodes).
//
// Run it from the builtinmac directory:
//
//	cd $GOROOT/src/cmd/compile/internal/rust/builtinmac
//	../../../../../../bin/go run internal/clonegen/main.go
//
// Flags: -syntax names the syntax package directory (default ../syntax),
// -o the output file (default clone_gen.go).
//
// The generator parses every non-test .go file of package syntax that
// matches the default build context, starts from the root types listed in
// [roots], and emits one function per reachable type:
//
//   - cloneT(x *syntax.T) *syntax.T for every struct type T reached through
//     a pointer, an interface or a root (nil in, nil out);
//   - cloneTVal(x *syntax.T) syntax.T for every struct type T reached by
//     value that needs a deep copy (x must be non-nil);
//   - cloneI(x syntax.I) syntax.I for every interface type I: a type switch
//     over every implementation, discovered through the interface's
//     unexported marker methods (`func (*ExprArray) exprKind() {}`).
//   - Pointers to empty structs (PatWild, StmtEmpty, ...) are shared: they
//     carry no state and Go may give all of them the same address.
//
// Value types (scalars, strings, base.*, structs without pointers, slices,
// maps or interfaces) are copied by assignment; TokenStream and LitValue are
// immutable and shared, as is any []byte. Structs that need a deep copy but
// have unexported fields are rejected unless [special] handles them.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/build"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// roots are the exported entry points: Clone<name> for syntax type typ.
// Struct roots take and return pointers unless byValue is set; interface
// roots take and return the interface; slice roots clone a []*typ.
var roots = []struct {
	name    string
	typ     string
	byValue bool
	slice   bool
}{
	{name: "Expr", typ: "Expr"},
	{name: "Ty", typ: "Ty"},
	{name: "Pat", typ: "Pat"},
	{name: "Item", typ: "Item"},
	{name: "AssocItem", typ: "AssocItem"},
	{name: "ForeignItem", typ: "ForeignItem"},
	{name: "Stmt", typ: "Stmt"},
	{name: "Block", typ: "Block"},
	{name: "Generics", typ: "Generics", byValue: true},
	{name: "Path", typ: "Path", byValue: true},
	{name: "FnDecl", typ: "FnDecl"},
	{name: "Param", typ: "Param"},
	{name: "Arm", typ: "Arm"},
	{name: "ExprField", typ: "ExprField"},
	{name: "PatField", typ: "PatField"},
	{name: "GenericParam", typ: "GenericParam"},
	{name: "FieldDef", typ: "FieldDef"},
	{name: "Variant", typ: "Variant"},
	{name: "WherePredicate", typ: "WherePredicate"},
	{name: "Attribute", typ: "Attribute"},
	{name: "Attrs", typ: "Attribute", slice: true},
	{name: "Crate", typ: "Crate"},
	{name: "MacCall", typ: "MacCall"},
	{name: "AnonConst", typ: "AnonConst"},
	{name: "Lifetime", typ: "Lifetime"},
	{name: "GenericBound", typ: "GenericBound"},
	{name: "TyPattern", typ: "TyPattern"},
}

// shared are syntax types that are immutable and shared by the clone.
var shared = map[string]bool{
	"TokenStream": true,
	"LitValue":    true,
}

// special are struct types with unexported fields cloned through their
// exported API. fields lists the expected unexported fields (so a change
// to the type is noticed), deps the value clones the body uses, and body
// is the Val function body (x is the *syntax.T argument).
var special = map[string]struct {
	fields []string
	deps   []string
	body   string
}{
	"FormatArguments": {
		fields: []string{"arguments", "numUnnamedArgs", "numExplicitArgs", "names"},
		deps:   []string{"FormatArgument"},
		body: `var y syntax.FormatArguments
	args := x.AllArgs()
	for i := range args {
		y.Add(cloneFormatArgumentVal(&args[i]))
	}
	return y`,
	},
}

var scalars = map[string]bool{
	"bool": true, "string": true, "byte": true, "rune": true,
	"int": true, "int8": true, "int16": true, "int32": true, "int64": true,
	"uint": true, "uint8": true, "uint16": true, "uint32": true, "uint64": true, "uintptr": true,
	"float32": true, "float64": true, "complex64": true, "complex128": true,
}

type typeDecl struct {
	name string
	typ  ast.Expr // the type expression of the declaration
	pos  token.Pos
}

type gen struct {
	fset    *token.FileSet
	decls   map[string]*typeDecl
	order   []string                   // declaration order
	methods map[string]map[string]bool // receiver type -> method names (pointer receivers)
	valRecv map[string]map[string]bool // receiver type -> method names (value receivers)

	deepMemo   map[string]bool
	needPtr    map[string]bool
	needVal    map[string]bool
	needIfc    map[string]bool
	queue      []string // "ptr:T", "val:T", "ifc:T"
	errs       []string
	usesSlices bool
}

func main() {
	syntaxDir := flag.String("syntax", "../syntax", "syntax package directory")
	out := flag.String("o", "clone_gen.go", "output file")
	flag.Parse()

	g := &gen{
		fset:     token.NewFileSet(),
		decls:    map[string]*typeDecl{},
		methods:  map[string]map[string]bool{},
		valRecv:  map[string]map[string]bool{},
		deepMemo: map[string]bool{},
		needPtr:  map[string]bool{},
		needVal:  map[string]bool{},
		needIfc:  map[string]bool{},
	}
	if err := g.load(*syntaxDir); err != nil {
		fmt.Fprintln(os.Stderr, "clonegen:", err)
		os.Exit(1)
	}
	src := g.generate()
	if len(g.errs) > 0 {
		for _, e := range g.errs {
			fmt.Fprintln(os.Stderr, "clonegen:", e)
		}
		os.Exit(1)
	}
	formatted, err := format.Source(src)
	if err != nil {
		fmt.Fprintln(os.Stderr, "clonegen: formatting output:", err)
		os.Stdout.Write(src)
		os.Exit(1)
	}
	if err := os.WriteFile(*out, formatted, 0o666); err != nil {
		fmt.Fprintln(os.Stderr, "clonegen:", err)
		os.Exit(1)
	}
}

// load parses the syntax package and records type and method declarations.
func (g *gen) load(dir string) error {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var names []string
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		if ok, err := build.Default.MatchFile(dir, n); err != nil {
			return err
		} else if !ok {
			continue
		}
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		f, err := parser.ParseFile(g.fset, filepath.Join(dir, n), nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		if f.Name.Name != "syntax" {
			return fmt.Errorf("%s: package %s, want syntax", n, f.Name.Name)
		}
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.GenDecl:
				if d.Tok != token.TYPE {
					continue
				}
				for _, s := range d.Specs {
					ts := s.(*ast.TypeSpec)
					if ts.TypeParams != nil {
						continue
					}
					g.decls[ts.Name.Name] = &typeDecl{name: ts.Name.Name, typ: ts.Type, pos: ts.Pos()}
					g.order = append(g.order, ts.Name.Name)
				}
			case *ast.FuncDecl:
				if d.Recv == nil || len(d.Recv.List) != 1 {
					continue
				}
				m := g.methods
				rt := d.Recv.List[0].Type
				if st, ok := rt.(*ast.StarExpr); ok {
					rt = st.X
				} else {
					m = g.valRecv
				}
				id, ok := rt.(*ast.Ident)
				if !ok {
					continue
				}
				if m[id.Name] == nil {
					m[id.Name] = map[string]bool{}
				}
				m[id.Name][d.Name.Name] = true
			}
		}
	}
	return nil
}

func (g *gen) errorf(format string, args ...any) {
	g.errs = append(g.errs, fmt.Sprintf(format, args...))
}

func (g *gen) str(e ast.Expr) string {
	var b bytes.Buffer
	format.Node(&b, g.fset, e)
	return b.String()
}

// deep reports whether a value of type e needs more than an assignment to
// be copied without sharing.
func (g *gen) deep(e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.Ident:
		if scalars[e.Name] {
			return false
		}
		return g.deepNamed(e.Name)
	case *ast.SelectorExpr:
		return false // base value types
	case *ast.ParenExpr:
		return g.deep(e.X)
	case *ast.StarExpr, *ast.MapType, *ast.InterfaceType, *ast.FuncType, *ast.ChanType:
		return true
	case *ast.ArrayType:
		if e.Len == nil {
			return !isByte(e.Elt)
		}
		return g.deep(e.Elt)
	case *ast.StructType:
		for _, f := range e.Fields.List {
			if g.deep(f.Type) {
				return true
			}
		}
		return false
	}
	g.errorf("unsupported type expression %s", g.str(e))
	return false
}

func (g *gen) deepNamed(name string) bool {
	if shared[name] {
		return false
	}
	if v, ok := g.deepMemo[name]; ok {
		return v
	}
	d := g.decls[name]
	if d == nil {
		g.errorf("unknown type %s", name)
		return false
	}
	g.deepMemo[name] = true // value recursion is impossible; break pointer cycles conservatively
	v := g.deep(d.typ)
	g.deepMemo[name] = v
	return v
}

func isByte(e ast.Expr) bool {
	id, ok := e.(*ast.Ident)
	return ok && (id.Name == "byte" || id.Name == "uint8")
}

// underlying returns the declared type expression of a syntax named type,
// following named-to-named declarations.
func (g *gen) underlying(name string) ast.Expr {
	for range 100 {
		d := g.decls[name]
		if d == nil {
			return nil
		}
		id, ok := d.typ.(*ast.Ident)
		if !ok || scalars[id.Name] {
			return d.typ
		}
		name = id.Name
	}
	return nil
}

func (g *gen) isStruct(name string) bool {
	_, ok := g.underlying(name).(*ast.StructType)
	return ok && !scalars[name]
}

func (g *gen) isInterface(name string) bool {
	_, ok := g.underlying(name).(*ast.InterfaceType)
	return ok && !scalars[name]
}

func (g *gen) need(kind, name string) string {
	var m map[string]bool
	var fn string
	switch kind {
	case "ptr":
		m, fn = g.needPtr, "clone"+name
	case "val":
		m, fn = g.needVal, "clone"+name+"Val"
	case "ifc":
		m, fn = g.needIfc, "clone"+name
	}
	if !m[name] {
		m[name] = true
		g.queue = append(g.queue, kind+":"+name)
	}
	return fn
}

// cloneCode returns a Go expression evaluating to a copy of src (an
// addressable expression of type e) that shares nothing mutable with it,
// or "" if assignment suffices. ctx names the location for errors.
func (g *gen) cloneCode(e ast.Expr, src, ctx string) string {
	if !g.deep(e) {
		return ""
	}
	switch e := e.(type) {
	case *ast.ParenExpr:
		return g.cloneCode(e.X, src, ctx)
	case *ast.Ident:
		switch {
		case g.isStruct(e.Name):
			return g.need("val", e.Name) + "(&" + src + ")"
		case g.isInterface(e.Name):
			return g.need("ifc", e.Name) + "(" + src + ")"
		}
	case *ast.StarExpr:
		if id, ok := e.X.(*ast.Ident); ok && g.isStruct(id.Name) {
			return g.need("ptr", id.Name) + "(" + src + ")"
		}
	case *ast.ArrayType:
		if e.Len != nil {
			break
		}
		switch elt := e.Elt.(type) {
		case *ast.StarExpr:
			if id, ok := elt.X.(*ast.Ident); ok && g.isStruct(id.Name) {
				return "cloneSlice(" + src + ", " + g.need("ptr", id.Name) + ")"
			}
		case *ast.Ident:
			switch {
			case !g.deep(elt):
				g.usesSlices = true
				return "slices.Clone(" + src + ")"
			case g.isStruct(elt.Name):
				return "cloneValSlice(" + src + ", " + g.need("val", elt.Name) + ")"
			case g.isInterface(elt.Name):
				return "cloneSlice(" + src + ", " + g.need("ifc", elt.Name) + ")"
			}
		case *ast.SelectorExpr:
			g.usesSlices = true
			return "slices.Clone(" + src + ")"
		}
	}
	g.errorf("%s: cannot clone type %s", ctx, g.str(e))
	return ""
}

func (g *gen) structType(name string) *ast.StructType {
	st, _ := g.underlying(name).(*ast.StructType)
	return st
}

// genVal emits cloneTVal for struct type name.
func (g *gen) genVal(b *bytes.Buffer, name string) {
	fmt.Fprintf(b, "func clone%sVal(x *syntax.%s) syntax.%s {\n", name, name, name)
	if !g.deepNamed(name) {
		b.WriteString("\treturn *x\n}\n\n")
		return
	}
	st := g.structType(name)
	var unexported []string
	for _, f := range st.Fields.List {
		for _, n := range fieldNames(f) {
			if !ast.IsExported(n) {
				unexported = append(unexported, n)
			}
		}
	}
	if sp, ok := special[name]; ok {
		if strings.Join(sp.fields, ",") != strings.Join(unexported, ",") {
			g.errorf("syntax.%s: unexported fields %v, special case expects %v", name, unexported, sp.fields)
		}
		for _, d := range sp.deps {
			g.need("val", d)
		}
		fmt.Fprintf(b, "\t%s\n}\n\n", sp.body)
		return
	}
	if len(unexported) > 0 {
		g.errorf("syntax.%s needs a deep copy but has unexported fields %v; add a special case", name, unexported)
	}
	b.WriteString("\ty := *x\n")
	for _, f := range st.Fields.List {
		for _, n := range fieldNames(f) {
			if c := g.cloneCode(f.Type, "x."+n, "syntax."+name+"."+n); c != "" {
				fmt.Fprintf(b, "\ty.%s = %s\n", n, c)
			}
		}
	}
	b.WriteString("\treturn y\n}\n\n")
}

func (g *gen) genPtr(b *bytes.Buffer, name string) {
	if st := g.structType(name); len(st.Fields.List) == 0 {
		// Zero-size values carry no state, and Go may give every
		// allocation of one the same address anyway.
		fmt.Fprintf(b, "func clone%s(x *syntax.%s) *syntax.%s { return x }\n\n", name, name, name)
		return
	}
	fmt.Fprintf(b, "func clone%s(x *syntax.%s) *syntax.%s {\n\tif x == nil {\n\t\treturn nil\n\t}\n", name, name, name)
	if g.deepNamed(name) {
		fmt.Fprintf(b, "\ty := %s(x)\n", g.need("val", name))
	} else {
		b.WriteString("\ty := *x\n")
	}
	b.WriteString("\treturn &y\n}\n\n")
}

func fieldNames(f *ast.Field) []string {
	if len(f.Names) == 0 {
		t := f.Type
		if st, ok := t.(*ast.StarExpr); ok {
			t = st.X
		}
		switch t := t.(type) {
		case *ast.Ident:
			return []string{t.Name}
		case *ast.SelectorExpr:
			return []string{t.Sel.Name}
		}
		return nil
	}
	var r []string
	for _, n := range f.Names {
		r = append(r, n.Name)
	}
	return r
}

// markers returns the unexported methods of interface name, including
// those of embedded interfaces.
func (g *gen) markers(name string) []string {
	it, _ := g.underlying(name).(*ast.InterfaceType)
	var r []string
	for _, m := range it.Methods.List {
		if len(m.Names) == 0 {
			id, ok := m.Type.(*ast.Ident)
			if !ok || !g.isInterface(id.Name) {
				g.errorf("syntax.%s: unsupported embedded type %s", name, g.str(m.Type))
				continue
			}
			r = append(r, g.markers(id.Name)...)
			continue
		}
		for _, n := range m.Names {
			if !ast.IsExported(n.Name) {
				r = append(r, n.Name)
			}
		}
	}
	return r
}

// impls returns the implementations of interface name in declaration order.
func (g *gen) impls(name string) []string {
	ms := g.markers(name)
	if len(ms) == 0 {
		g.errorf("syntax.%s: interface has no unexported marker methods", name)
		return nil
	}
	for t, vm := range g.valRecv {
		for _, m := range ms {
			if vm[m] {
				g.errorf("syntax.%s: marker method %s of %s has a value receiver", t, m, name)
			}
		}
	}
	var r []string
	for _, t := range g.order {
		has := g.methods[t]
		ok := true
		for _, m := range ms {
			if !has[m] {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		if !g.isStruct(t) {
			g.errorf("syntax.%s implements %s but is not a struct", t, name)
			continue
		}
		r = append(r, t)
	}
	if len(r) == 0 {
		g.errorf("syntax.%s: no implementations found", name)
	}
	return r
}

func (g *gen) genIfc(b *bytes.Buffer, name string) {
	fmt.Fprintf(b, "func clone%s(x syntax.%s) syntax.%s {\n\tswitch x := x.(type) {\n\tcase nil:\n\t\treturn nil\n", name, name, name)
	for _, t := range g.impls(name) {
		fmt.Fprintf(b, "\tcase *syntax.%s:\n\t\treturn %s(x)\n", t, g.need("ptr", t))
	}
	fmt.Fprintf(b, "\tdefault:\n\t\tbase.Bugf(\"clone%s: unexpected %%T\", x)\n\t\treturn nil\n\t}\n}\n\n", name)
}

func (g *gen) generate() []byte {
	var api bytes.Buffer
	for _, r := range roots {
		if g.decls[r.typ] == nil {
			g.errorf("root %s: unknown type syntax.%s", r.name, r.typ)
			continue
		}
		switch {
		case r.slice:
			fmt.Fprintf(&api, "// Clone%s deep-copies a slice of *syntax.%s (nil stays nil).\n", r.name, r.typ)
			fmt.Fprintf(&api, "func Clone%s(x []*syntax.%s) []*syntax.%s { return cloneSlice(x, %s) }\n\n", r.name, r.typ, r.typ, g.need("ptr", r.typ))
		case g.isInterface(r.typ):
			fmt.Fprintf(&api, "// Clone%s deep-copies a syntax.%s (nil stays nil).\n", r.name, r.typ)
			fmt.Fprintf(&api, "func Clone%s(x syntax.%s) syntax.%s { return %s(x) }\n\n", r.name, r.typ, r.typ, g.need("ifc", r.typ))
		case !g.isStruct(r.typ):
			g.errorf("root %s: syntax.%s is neither a struct nor an interface", r.name, r.typ)
		case r.byValue:
			fn := g.need("val", r.typ)
			if !g.deepNamed(r.typ) {
				fn = ""
			}
			fmt.Fprintf(&api, "// Clone%s deep-copies a syntax.%s; x must be non-nil.\n", r.name, r.typ)
			if fn == "" {
				fmt.Fprintf(&api, "func Clone%s(x *syntax.%s) syntax.%s { return *x }\n\n", r.name, r.typ, r.typ)
			} else {
				fmt.Fprintf(&api, "func Clone%s(x *syntax.%s) syntax.%s { return %s(x) }\n\n", r.name, r.typ, r.typ, fn)
			}
		default:
			fmt.Fprintf(&api, "// Clone%s deep-copies a *syntax.%s (nil stays nil).\n", r.name, r.typ)
			fmt.Fprintf(&api, "func Clone%s(x *syntax.%s) *syntax.%s { return %s(x) }\n\n", r.name, r.typ, r.typ, g.need("ptr", r.typ))
		}
	}

	// Generate bodies until no new function is requested; each body is
	// kept per function so the output order is independent of discovery.
	bodies := map[string]string{}
	for len(g.queue) > 0 {
		q := g.queue[0]
		g.queue = g.queue[1:]
		kind, name, _ := strings.Cut(q, ":")
		var b bytes.Buffer
		switch kind {
		case "ptr":
			g.genPtr(&b, name)
		case "val":
			g.genVal(&b, name)
		case "ifc":
			g.genIfc(&b, name)
		}
		bodies[q] = b.String()
	}
	keys := make([]string, 0, len(bodies))
	for k := range bodies {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		ki, ni, _ := strings.Cut(keys[i], ":")
		kj, nj, _ := strings.Cut(keys[j], ":")
		if ni != nj {
			return ni < nj
		}
		return ki < kj // ifc/ptr before val
	})

	var b bytes.Buffer
	b.WriteString(`// Code generated by internal/clonegen; DO NOT EDIT.

// Deep copies of the syntax AST (rustc's .clone() on AST nodes), so that
// two AST positions never share a node: the expander assigns NodeIds in
// place. Regenerate after changing package syntax:
//
//	cd $GOROOT/src/cmd/compile/internal/rust/builtinmac
//	../../../../../../bin/go run internal/clonegen/main.go
//
// Conventions:
//   - cloneT(x *syntax.T) *syntax.T copies a struct reached through a
//     pointer; nil in, nil out.
//   - cloneTVal(x *syntax.T) syntax.T copies a struct reached by value;
//     x must be non-nil.
//   - cloneI(x syntax.I) syntax.I copies an interface value by switching
//     over every implementation; a nil interface stays nil and a typed nil
//     pointer stays a typed nil pointer.
//   - Slices get new backing arrays; nil stays nil, empty stays empty.
//   - Scalars, strings, base.* values, Token, Lit and other pointer-free
//     structs are copied by assignment; TokenStream, LitValue and []byte
//     are immutable and shared.
//   - Pointers to empty structs are shared: they carry no state.
//   - FormatArguments is rebuilt through FormatArguments.Add.
//
// Exported entry points: Clone<Root> for the roots listed in
// internal/clonegen.

package builtinmac

import (
`)
	if g.usesSlices {
		b.WriteString("\t\"slices\"\n\n")
	}
	b.WriteString(`	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

`)
	b.Write(api.Bytes())
	b.WriteString(`// cloneSlice copies s applying f to each element; nil stays nil.
func cloneSlice[E any](s []E, f func(E) E) []E {
	if s == nil {
		return nil
	}
	r := make([]E, len(s))
	for i, e := range s {
		r[i] = f(e)
	}
	return r
}

// cloneValSlice copies s applying f to each element's address; nil stays nil.
func cloneValSlice[E any](s []E, f func(*E) E) []E {
	if s == nil {
		return nil
	}
	r := make([]E, len(s))
	for i := range s {
		r[i] = f(&s[i])
	}
	return r
}

`)
	for _, k := range keys {
		b.WriteString(bodies[k])
	}
	return b.Bytes()
}
