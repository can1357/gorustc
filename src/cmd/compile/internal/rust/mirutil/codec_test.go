package mirutil

import (
	"bytes"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/codec"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/layout"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/ty"
)

// rawBodyHooks are in-process MIR codec hooks: spans, symbols and DefIds
// as raw session values, allocations in tcx's map.
type rawBodyHooks struct {
	hir.RawCodecHooks
	tcx *middle.Ctxt
}

func (h rawBodyHooks) AdtDef(d base.DefId) *ty.AdtDef { return h.tcx.AdtDef(d) }
func (h rawBodyHooks) AllocMap() *mir.AllocMap        { return h.tcx.AllocMap() }

// encodeBodies encodes bodies (in order) through one local ty scope.
func encodeBodies(h rawBodyHooks, bodies []*mir.Body) []byte {
	var w codec.Writer
	te := ty.NewEnc(&w, h)
	for _, b := range bodies {
		mir.EncodeBody(te, b, h)
	}
	te.Release()
	return w.Bytes()
}

func decodeBodies(t *testing.T, h rawBodyHooks, data []byte, n int) []*mir.Body {
	t.Helper()
	td := ty.NewDec(codec.NewReader(data), h)
	defer td.Release()
	out := make([]*mir.Body, n)
	for i := range out {
		b, err := mir.DecodeBody(td, h)
		if err != nil {
			t.Fatalf("decoding body %d: %v", i, err)
		}
		out[i] = b
	}
	if !td.Reader().Done() {
		t.Fatalf("%d bytes left after decoding", len(data)-td.Reader().Pos())
	}
	return out
}

var (
	allocIdRE  = regexp.MustCompile(`\balloc[0-9]+\b`)
	allocNumRE = regexp.MustCompile(`^[0-9]+|\balloc[0-9]+`)
)

// renumberAllocs replaces allocation ids by their order of first
// appearance and sorts the allocation sections after the body (printed in
// descending id order) with their ids erased: the only differences a
// roundtrip may introduce, since decoded allocations get fresh ids.
func renumberAllocs(s string) string {
	ids := map[string]string{}
	s = allocIdRE.ReplaceAllStringFunc(s, func(a string) string {
		if n, ok := ids[a]; ok {
			return n
		}
		n := "alloc" + strconv.Itoa(len(ids)+1)
		ids[a] = n
		return n
	})
	// Allocation sections that the body text does not mention (string
	// constants print as literals) are numbered by section order, which
	// follows the raw ids: compare the sections as a set with their ids
	// erased. Their content is checked exactly by re-encoding.
	parts := strings.Split(s, "\n\nalloc")
	for i := range parts {
		parts[i] = strings.TrimRight(parts[i], "\n")
		if i > 0 {
			parts[i] = allocNumRE.ReplaceAllString(parts[i], "allocN")
		}
	}
	sort.Strings(parts[1:])
	return strings.Join(parts, "\n\nalloc")
}

// codecTestBodies returns the fidelity bodies plus a body whose constants
// refer to memory with pointers, a static and a function.
func codecTestBodies(t *testing.T, fe *fidelityEnv) []*mir.Body {
	bodies := fidelityBodies(fe)
	names := make([]string, 0, len(bodies))
	for n := range bodies {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []*mir.Body
	for _, n := range names {
		out = append(out, bodies[n])
	}

	am := fe.tcx.AllocMap()
	str := am.ReserveAndSetMemoryDedup(mir.AllocationFromBytes([]byte("hello"), 1, ty.Immut), 0)
	inner := mir.NewAllocation(16, 8, true, ty.Immut)
	inner.Provenance.InsertPtr(0, mir.ProvenanceOf(str).AsImmutable())
	inner.Init.SetRange(9, 16, false)
	innerId := am.ReserveAndSetMemoryDedup(inner, 0)
	static := am.ReserveAndSetStaticAlloc(fe.byName["f01_add"])
	fnAlloc := am.ReserveAndSetFnAlloc(ty.NewInstance(fe.byName["f01_add"], ty.GenericArgs{}), 7)
	middle.EvalStaticInitializerQuery.ProvideFor(fe.tcx, func(*middle.Ctxt, base.DefId) mir.EvalStaticInitializerResult {
		return mir.EvalStaticInitializerResult{Alloc: mir.AllocationFromBytes([]byte{1, 2, 3, 4}, 4, ty.Immut)}
	})
	T := ty.Types
	refU8 := ty.NewRef(T.U8, ty.Immut)
	pair := ty.NewTup(refU8, T.U64)
	middle.LayoutOfQuery.ProvideFor(fe.tcx, func(_ *middle.Ctxt, k middle.LayoutKey) middle.LayoutResult {
		d := &layout.LayoutData{Size: 8, BackendRepr: layout.BackendRepr{Kind: layout.ReprScalar}, Variants: layout.Variants{Kind: layout.VariantsSingle}}
		switch k.Ty {
		case refU8, T.U64:
		case pair:
			d.Size = 16
			d.BackendRepr = layout.MemoryRepr(true)
			d.Fields = layout.FieldsShape{Kind: layout.FieldsArbitrary, Offsets: []layout.Size{0, 8}}
		default:
			t.Fatalf("unexpected layout_of(%v)", k.Ty)
		}
		return middle.LayoutResult{Layout: layout.TyAndLayout{Ty: k.Ty, LayoutData: d}}
	})
	b := mir.NewBody(mir.ItemSource(fe.byName["f28_unit"]), []mir.BasicBlockData{{
		Statements: []mir.Statement{
			{Kind: mir.StmtAssign, Place: mir.PlaceFromLocal(1), Rvalue: &mir.Use{Operand: mir.ConstantOf(&mir.ConstOperand{
				Const: mir.ValConst(mir.IndirectValue(innerId, 0), pair)})}},
			{Kind: mir.StmtAssign, Place: mir.PlaceFromLocal(2), Rvalue: &mir.Use{Operand: mir.ConstantOf(&mir.ConstOperand{
				Const: mir.ScalarConst(mir.ScalarFromPointer(mir.Pointer{Prov: mir.ProvenanceOf(static)}), refU8)})}},
			{Kind: mir.StmtAssign, Place: mir.PlaceFromLocal(3), Rvalue: &mir.Use{Operand: mir.ConstantOf(&mir.ConstOperand{
				Const: mir.ScalarConst(mir.ScalarFromPointer(mir.Pointer{Prov: mir.ProvenanceOf(fnAlloc)}), refU8)})}},
			{Kind: mir.StmtAssign, Place: mir.PlaceFromLocal(4), Rvalue: &mir.Use{Operand: mir.ConstantOf(&mir.ConstOperand{
				Const: mir.ValConst(mir.IndirectValue(innerId, 0), pair)})}},
		},
		Terminator: &mir.Terminator{Kind: &mir.Return{}},
	}}, []mir.SourceScopeData{{ParentScope: mir.NoSourceScope, InlinedParentScope: mir.NoSourceScope}},
		[]mir.LocalDecl{mir.NewLocalDecl(T.Unit, base.Span{}), mir.NewLocalDecl(pair, base.Span{}),
			mir.NewLocalDecl(refU8, base.Span{}), mir.NewLocalDecl(refU8, base.Span{}), mir.NewLocalDecl(pair, base.Span{})},
		0, nil, base.Span{}, nil)
	out = append(out, b)

	// A coroutine body: CoroutineInfo with a layout and a nested drop body.
	m := mir.NewBitMatrix(2, 2)
	m.Insert(0, 1)
	m.Insert(1, 0)
	l := &mir.CoroutineLayout{
		FieldTys:          []mir.CoroutineSavedTy{{Ty: T.U32, DebuginfoName: "x"}, {Ty: T.Bool, IgnoreForTraits: true}},
		VariantFields:     [][]mir.CoroutineSavedLocal{nil, {}, {0, 1}},
		VariantSourceInfo: []mir.SourceInfo{{}, {}, {}},
		StorageConflicts:  m,
	}
	ret := func() []mir.BasicBlockData {
		return []mir.BasicBlockData{{Terminator: &mir.Terminator{Kind: &mir.Return{}}}}
	}
	scopes := func() []mir.SourceScopeData {
		return []mir.SourceScopeData{{ParentScope: mir.NoSourceScope, InlinedParentScope: mir.NoSourceScope}}
	}
	drop := mir.NewBody(mir.ItemSource(fe.byName["f28_unit"]), ret(), scopes(),
		[]mir.LocalDecl{mir.NewLocalDecl(T.Unit, base.Span{})}, 0, nil, base.Span{}, nil)
	co := mir.NewBody(mir.ItemSource(fe.byName["f28_unit"]), ret(), scopes(),
		[]mir.LocalDecl{mir.NewLocalDecl(T.Unit, base.Span{})}, 0, nil, base.Span{},
		&mir.CoroutineInfo{YieldTy: T.U32, CoroutineLayout: l, CoroutineDrop: drop})
	return append(out, co)
}

// TestBodyCodecRoundtrip encodes bodies, decodes them and checks that the
// decoded bodies print identically (up to allocation numbering) and
// re-encode to the same bytes.
func TestBodyCodecRoundtrip(t *testing.T) {
	fe := newFidelityEnv(t)
	h := rawBodyHooks{tcx: fe.tcx}
	bodies := codecTestBodies(t, fe)
	data := encodeBodies(h, bodies)
	got := decodeBodies(t, h, data, len(bodies))
	for i, b := range bodies {
		want := renumberAllocs(PrintBody(fe.tcx, b))
		if g := renumberAllocs(PrintBody(fe.tcx, got[i])); g != want {
			t.Errorf("body %d prints differently after a roundtrip:\n--- got\n%s--- want\n%s", i, g, want)
		}
	}
	if again := encodeBodies(h, got); !bytes.Equal(again, data) {
		t.Errorf("re-encoding the decoded bodies gives different bytes (%d vs %d)", len(again), len(data))
	}
	// Each body alone, with its own ty scope.
	for i, b := range bodies {
		one := encodeBodies(h, []*mir.Body{b})
		if g := decodeBodies(t, h, one, 1)[0]; renumberAllocs(PrintBody(fe.tcx, g)) != renumberAllocs(PrintBody(fe.tcx, b)) {
			t.Errorf("body %d alone: roundtrip differs:\n%s\n---\n%s", i, renumberAllocs(PrintBody(fe.tcx, g)), renumberAllocs(PrintBody(fe.tcx, b)))
		}
	}
	// The decoded body is independent of the original: mutating it in
	// place does not touch the source.
	withAllocs := len(got) - 2
	got[withAllocs].Block(0).Statements[0].Kind = mir.StmtNop
	if bodies[withAllocs].Block(0).Statements[0].Kind == mir.StmtNop {
		t.Errorf("decoded body shares statements with the original")
	}
	t.Logf("%d bodies, %d bytes", len(bodies), len(data))
}

// TestBodyCodecCorrupt checks that truncated input gives errors, not
// panics.
func TestBodyCodecCorrupt(t *testing.T) {
	fe := newFidelityEnv(t)
	h := rawBodyHooks{tcx: fe.tcx}
	bodies := codecTestBodies(t, fe)
	data := encodeBodies(h, bodies[len(bodies)-2:])
	for n := 0; n < len(data); n += max(1, len(data)/97) {
		td := ty.NewDec(codec.NewReader(data[:n]), h)
		_, err := mir.DecodeBody(td, h)
		if err == nil {
			_, err = mir.DecodeBody(td, h)
		}
		if err == nil {
			t.Errorf("truncation to %d bytes decoded without error", n)
		}
		td.Release()
	}
}
