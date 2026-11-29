package expand

import (
	"testing"

	"cmd/compile/internal/rust/syntax"
)

// identCtxtDump collects the hygiene marks of path expressions.
type identCtxtDump struct {
	syntax.DefaultVisitor
	t     *testing.T
	marks [][]string
}

func (d *identCtxtDump) VisitExpr(v syntax.Visitor, e *syntax.Expr) {
	if p, ok := e.Kind.(*syntax.ExprPath); ok {
		id := p.Path.Segments[0].Ident
		var marks []string
		for _, m := range id.Span.Ctxt.Marks() {
			marks = append(marks, m.Expn.String()+":"+m.Transparency.String()+":"+m.Expn.ExpnData().Kind.Descr())
		}
		d.marks = append(d.marks, marks)
	}
	syntax.WalkExpr(v, e)
}

// TestNestedMacroIdentMarks: an identifier substituted for `$x` into the
// body of a macro_rules defined by another macro gets the inner macro's
// mark when that macro expands (rustc marks NtIdent spans too), which is
// what makes `let x = 3` invisible to it (rustc prints (2, 0)).
func TestNestedMacroIdentMarks(t *testing.T) {
	src := "fn f() {\n let x = 0;\n macro_rules! m { ($m1:ident, $x:ident) => { macro_rules! $m1 { () => { ($x, x) } } } }\n let x = 2;\n m!(m2, x);\n let x = 3;\n let _r = m2!();\n}\n"
	out, res, _, err := expandSource(t, src, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = out
	d := &identCtxtDump{t: t}
	d.VisitCrate(d, res.Crate)
	if len(d.marks) != 2 || len(d.marks[0]) != 1 || len(d.marks[1]) != 2 {
		t.Fatalf("marks %v, want [[m2!] [m! m2!]]", d.marks)
	}
}
