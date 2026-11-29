package mir

import (
	"encoding/binary"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/hir"
	"cmd/compile/internal/rust/ty"
)

// PrintEnv supplies what the MIR printer needs beyond type printing. It is
// implemented over *middle.Ctxt by mirutil.PrintEnv.
type PrintEnv interface {
	ty.PrintEnv
	// DefKind returns the kind of a definition.
	DefKind(def base.DefId) base.DefKind
	// AdtDef returns the definition of an ADT.
	AdtDef(def base.DefId) *ty.AdtDef
	// StaticMutability returns the mutability of a static.
	StaticMutability(def base.DefId) ty.Mutability
	// IsForeignItem reports whether def is declared in an extern block.
	IsForeignItem(def base.DefId) bool
	// ClosureCaptureNames returns the names of the captured places of a
	// closure or coroutine, in field order (rustc closure_captures
	// to_symbol).
	ClosureCaptureNames(def base.DefId) []string
	// DefSpan returns the span of a definition.
	DefSpan(def base.DefId) base.Span
	// SpanString formats a span as rustc's span_to_diagnostic_string
	// (`file:line:col: line:col`).
	SpanString(sp base.Span) string
	// TryGetGlobalAlloc returns what an AllocId refers to.
	TryGetGlobalAlloc(id AllocId) (GlobalAlloc, bool)
	// EvalStaticInitializer returns the initial memory of a static.
	EvalStaticInitializer(def base.DefId) (*Allocation, bool)
	// DestructureConst splits an aggregate constant value of type t into
	// its variant (for enums) and field values (rustc
	// try_destructure_mir_constant_for_user_output).
	DestructureConst(v ConstValue, t *ty.Ty) (variant VariantIdx, fields []ConstValue, fieldTys []*ty.Ty, ok bool)
	// RequiresCallerLocation reports an instance with an implicit caller
	// location argument (#[track_caller]).
	RequiresCallerLocation(k ty.InstanceKind) bool
}

const indent = "    "

// PrintBody formats b like rustc's `--emit=mir` / `-Zdump-mir` output for
// one body (rustc MirWriter::write_mir_fn without extra comments): the
// signature, debug info and local declarations in their scope tree, the
// basic blocks, then the allocations the body refers to. The syntax of
// statements, terminators, rvalues, operands, places and constants is
// rustc's. See [NormalizeForDiff] for comparing against real rustc dumps.
func PrintBody(env PrintEnv, b *Body) string {
	p := &mirPrinter{env: env, b: b}
	p.writeIntro()
	n := b.BasicBlocks.Len()
	for i := range n {
		p.writeBasicBlock(BasicBlock(i))
		if i+1 != n {
			p.WriteString("\n")
		}
	}
	p.WriteString("}\n")
	p.writeAllocations()
	return p.String()
}

type mirPrinter struct {
	strings.Builder
	env PrintEnv
	b   *Body
	// noTrim is set while printing inside rustc's with_no_trimmed_paths
	// (casts, wrap_binder!), where trimmed Display falls back to visible
	// paths.
	noTrim bool
}

// style returns the style of rustc's plain Display at this point.
func (p *mirPrinter) style() ty.PrintStyle {
	if p.noTrim {
		return ty.NoTrimmedStyle
	}
	return ty.DisplayStyle
}

// untrimmed runs f under with_no_trimmed_paths.
func (p *mirPrinter) untrimmed(f func() string) string {
	was := p.noTrim
	p.noTrim = true
	defer func() { p.noTrim = was }()
	return f()
}

// ty formats a type as rustc's trimmed Display (signatures, constants,
// most of the body).
func (p *mirPrinter) ty(t *ty.Ty) string { return p.style().Ty(p.env, t) }

// tyN formats a type under with_no_trimmed_paths (local declarations,
// field projections, casts, `{:?}` of types).
func (p *mirPrinter) tyN(t *ty.Ty) string { return ty.NoTrimmedStyle.Ty(p.env, t) }

// headerStyle is the style of a body's signature path (rustc def_path_str
// under with_forced_impl_filename_line).
var headerStyle = ty.PrintStyle{Trimmed: true, ForcedImplFilenameLine: true}

func (p *mirPrinter) writeIntro() {
	p.writeSig()
	p.WriteString("{\n")
	if l := p.b.CoroutineLayoutRaw(); l != nil {
		p.writeCoroutineLayout(l)
	}
	children := map[SourceScope][]SourceScope{}
	for i, s := range p.b.SourceScopes {
		if s.ParentScope != NoSourceScope {
			children[s.ParentScope] = append(children[s.ParentScope], SourceScope(i))
		}
	}
	p.writeScopeTree(children, OutermostSourceScope, 1)
	p.WriteString("\n")
}

func (p *mirPrinter) writeSig() {
	b := p.b
	def := b.Source.DefId()
	kind := p.env.DefKind(def)
	isFn := false
	switch kind {
	case base.DefFn, base.DefAssocFn, base.DefCtor, base.DefSyntheticCoroutineBody, base.DefClosure:
		isFn = true
	}
	promoted, isPromoted := b.Source.Promoted.Get()
	switch {
	case isPromoted, kind == base.DefConst, kind == base.DefAssocConst:
		p.WriteString("const ")
	case kind == base.DefStatic:
		if p.env.StaticMutability(def) == ty.Mut {
			p.WriteString("static mut ")
		} else {
			p.WriteString("static ")
		}
	case isFn:
		p.WriteString("fn ")
	case kind == base.DefAnonConst, kind == base.DefInlineConst, kind == base.DefGlobalAsm:
	default:
		base.Bugf("mir: unexpected def kind %v in PrintBody", kind)
	}
	p.WriteString(headerStyle.DefPath(p.env, def, ty.GenericArgs{}))
	if isPromoted {
		p.WriteString("::" + promoted.String())
	}
	if !isPromoted && isFn {
		p.WriteString("(")
		for i := 1; i <= b.ArgCount; i++ {
			if i != 1 {
				p.WriteString(", ")
			}
			p.WriteString(Local(i).String() + ": " + p.ty(b.LocalDecls[i].Ty))
		}
		p.WriteString(") -> " + p.ty(b.ReturnTy()))
	} else {
		p.WriteString(": " + p.ty(b.ReturnTy()) + " =")
	}
	if y := b.YieldTy(); y != nil {
		p.WriteString("\nyields " + p.ty(y) + "\n")
	}
	p.WriteString(" ")
}

func (p *mirPrinter) writeCoroutineLayout(l *CoroutineLayout) {
	p.WriteString(indent + "coroutine layout {\n")
	for i, f := range l.FieldTys {
		ign := ""
		if f.IgnoreForTraits {
			ign = " (ignored for traits)"
		}
		fmt.Fprintf(p, "%s%sfield _s%d: %s%s;\n", indent, indent, i, p.ty(f.Ty), ign)
	}
	p.WriteString(indent + indent + "variant_fields = {\n")
	for v, fields := range l.VariantFields {
		names := make([]string, len(fields))
		for i, f := range fields {
			names[i] = "_s" + strconv.Itoa(int(f))
		}
		fmt.Fprintf(p, "%s%s%s%-9s(%d): [%s],\n", indent, indent, indent, CoroutineVariantName(VariantIdx(v)), v, strings.Join(names, ", "))
	}
	p.WriteString(indent + indent + "}\n")
	p.WriteString(indent + indent + "storage_conflicts = " + l.StorageConflicts.debugString() + "\n")
	p.WriteString(indent + "}\n")
}

// debugString formats the matrix as rustc's BitMatrix Debug: the set of
// (row, col) pairs.
func (m *BitMatrix) debugString() string {
	var parts []string
	for r := range m.rows {
		for _, c := range m.Row(r) {
			parts = append(parts, fmt.Sprintf("(_s%d, _s%d)", r, c))
		}
	}
	return "BitMatrix(" + strconv.Itoa(m.rows) + "x" + strconv.Itoa(m.cols) + ") {" + strings.Join(parts, ", ") + "}"
}

func (p *mirPrinter) writeScopeTree(children map[SourceScope][]SourceScope, parent SourceScope, depth int) {
	ind := strings.Repeat(indent, depth)
	b := p.b
	for i := range b.VarDebugInfo {
		v := &b.VarDebugInfo[i]
		if v.SourceInfo.Scope != parent {
			continue
		}
		p.WriteString(ind + "debug " + p.varDebugInfo(v) + ";\n")
	}
	if l := b.CoroutineLayoutRaw(); l != nil {
		for i, f := range l.FieldTys {
			if f.DebuginfoName != "" && f.SourceInfo.Scope == parent {
				fmt.Fprintf(p, "%scoroutine debug %s => _s%d;\n", ind, f.DebuginfoName, i)
			}
		}
	}
	for i := range b.LocalDecls {
		if i >= 1 && i <= b.ArgCount {
			continue
		}
		d := &b.LocalDecls[i]
		if d.SourceInfo.Scope != parent {
			continue
		}
		p.WriteString(ind + "let " + d.Mutability.PrefixStr() + Local(i).String() + ": " + p.tyN(d.Ty) + ";\n")
	}
	for _, child := range children[parent] {
		cd := &b.SourceScopes[child]
		special := ""
		if in := cd.Inlined; in != nil {
			track := ""
			if p.env.RequiresCallerLocation(in.Instance.Def) {
				track = "#[track_caller] "
			}
			special = " (inlined " + track + p.style().Instance(p.env, in.Instance) + ")"
		}
		fmt.Fprintf(p, "%sscope %d%s {\n", ind, child, special)
		p.writeScopeTree(children, child, depth+1)
		p.WriteString(ind + "}\n")
	}
}

func (p *mirPrinter) varDebugInfo(v *VarDebugInfo) string {
	var sb strings.Builder
	if c := v.Composite; c != nil {
		preFmtProjection(&sb, c.Projection)
		sb.WriteString("(" + v.Name + ": " + p.ty(c.Ty) + ")")
		p.postFmtProjection(&sb, c.Projection)
	} else {
		sb.WriteString(v.Name)
	}
	sb.WriteString(" => ")
	if v.Const != nil {
		sb.WriteString(p.constOperand(v.Const))
	} else {
		sb.WriteString(p.place(v.Place))
	}
	return sb.String()
}

func (p *mirPrinter) writeBasicBlock(bb BasicBlock) {
	d := p.b.Block(bb)
	cleanup := ""
	if d.IsCleanup {
		cleanup = " (cleanup)"
	}
	p.WriteString(indent + bb.String() + cleanup + ": {\n")
	for i := range d.Statements {
		p.WriteString(indent + indent + p.statement(&d.Statements[i]) + ";\n")
	}
	if d.Terminator != nil {
		p.WriteString(indent + indent + p.terminator(d.Terminator) + ";\n")
	}
	p.WriteString(indent + "}\n")
}

// FormatStatement returns the rustc Debug form of a statement (without the
// trailing `;`).
func FormatStatement(env PrintEnv, b *Body, s *Statement) string {
	return (&mirPrinter{env: env, b: b}).statement(s)
}

// FormatTerminator returns the rustc Debug form of a terminator (without
// the trailing `;`).
func FormatTerminator(env PrintEnv, b *Body, t *Terminator) string {
	return (&mirPrinter{env: env, b: b}).terminator(t)
}

// FormatPlace returns the rustc Debug form of a place.
func FormatPlace(env PrintEnv, pl Place) string { return (&mirPrinter{env: env}).place(pl) }

// FormatOperand returns the rustc Debug form of an operand.
func FormatOperand(env PrintEnv, op Operand) string { return (&mirPrinter{env: env}).operand(&op) }

// FormatRvalue returns the rustc Debug form of an rvalue.
func FormatRvalue(env PrintEnv, rv Rvalue) string { return (&mirPrinter{env: env}).rvalue(rv) }

// FormatConstOperand returns the rustc Display form of a constant operand.
func FormatConstOperand(env PrintEnv, c *ConstOperand) string {
	return (&mirPrinter{env: env}).constOperand(c)
}

func (p *mirPrinter) statement(s *Statement) string {
	switch s.Kind {
	case StmtAssign:
		return p.place(s.Place) + " = " + p.rvalue(s.Rvalue)
	case StmtStorageLive:
		return "StorageLive(" + s.Local.String() + ")"
	case StmtStorageDead:
		return "StorageDead(" + s.Local.String() + ")"
	case StmtSetDiscriminant:
		return "discriminant(" + p.place(s.Place) + ") = " + strconv.Itoa(int(s.VariantIndex))
	case StmtIntrinsic:
		in := s.Intrinsic
		if in.Kind == IntrinsicAssume {
			return "assume(" + p.operand(&in.Src) + ")"
		}
		return "copy_nonoverlapping(dst = " + p.operand(&in.Dst) + ", src = " + p.operand(&in.Src) + ", count = " + p.operand(&in.Count) + ")"
	case StmtConstEvalCounter:
		return "ConstEvalCounter"
	case StmtNop:
		return "nop"
	}
	base.Bugf("mir: unknown statement kind %d", s.Kind)
	return ""
}

func (p *mirPrinter) terminator(t *Terminator) string {
	var sb strings.Builder
	p.termHead(&sb, t.Kind)
	var buf [4]BasicBlock
	succ := AppendSuccessors(buf[:0], t)
	labels := successorLabels(t.Kind)
	if len(succ) != len(labels) {
		base.Bugf("mir: %d successors, %d labels", len(succ), len(labels))
	}
	unwind := Unwind(t)
	showUnwind := unwind != nil && unwind.Kind != UnwindCleanup
	fmtUnwind := func() {
		sb.WriteString("unwind ")
		switch unwind.Kind {
		case UnwindContinue:
			sb.WriteString("continue")
		case UnwindUnreachable:
			sb.WriteString("unreachable")
		case UnwindTerminateAction:
			sb.WriteString("terminate(" + unwind.Reason.AsShortStr() + ")")
		}
	}
	switch {
	case len(succ) == 0 && !showUnwind:
	case len(succ) == 0:
		sb.WriteString(" -> ")
		fmtUnwind()
	case len(succ) == 1 && !showUnwind:
		sb.WriteString(" -> " + succ[0].String())
	default:
		sb.WriteString(" -> [")
		for i, s := range succ {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString(labels[i] + ": " + s.String())
		}
		if showUnwind {
			sb.WriteString(", ")
			fmtUnwind()
		}
		sb.WriteString("]")
	}
	return sb.String()
}

func (p *mirPrinter) args(sb *strings.Builder, args []Spanned[Operand]) {
	for i := range args {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(p.operand(&args[i].Node))
	}
}

func (p *mirPrinter) termHead(sb *strings.Builder, k TerminatorKind) {
	switch k := k.(type) {
	case *Goto:
		sb.WriteString("goto")
	case *SwitchInt:
		sb.WriteString("switchInt(" + p.operand(&k.Discr) + ")")
	case *Return:
		sb.WriteString("return")
	case *CoroutineDrop:
		sb.WriteString("coroutine_drop")
	case *UnwindResume:
		sb.WriteString("resume")
	case *UnwindTerminate:
		sb.WriteString("terminate(" + k.Reason.AsShortStr() + ")")
	case *Yield:
		sb.WriteString(p.place(k.ResumeArg) + " = yield(" + p.operand(&k.Value) + ")")
	case *Unreachable:
		sb.WriteString("unreachable")
	case *Drop:
		sb.WriteString("drop(" + p.place(k.Place) + ")")
	case *Call:
		sb.WriteString(p.place(k.Destination) + " = " + p.operand(&k.Func) + "(")
		p.args(sb, k.Args)
		sb.WriteString(")")
	case *TailCall:
		sb.WriteString("tailcall " + p.operand(&k.Func) + "(")
		p.args(sb, k.Args)
		sb.WriteString(")")
	case *Assert:
		sb.WriteString("assert(")
		if !k.Expected {
			sb.WriteString("!")
		}
		sb.WriteString(p.operand(&k.Cond) + ", ")
		p.assertArgs(sb, k.Msg)
		sb.WriteString(")")
	case *InlineAsm:
		sb.WriteString("asm!(\"")
		for _, piece := range k.Template {
			if piece.IsPlaceholder {
				if piece.Modifier != 0 {
					fmt.Fprintf(sb, "{%d:%c}", piece.OperandIdx, piece.Modifier)
				} else {
					fmt.Fprintf(sb, "{%d}", piece.OperandIdx)
				}
				continue
			}
			for _, c := range piece.String {
				switch c {
				case '{':
					sb.WriteString("{{")
				case '}':
					sb.WriteString("}}")
				default:
					sb.WriteRune(c)
				}
			}
		}
		sb.WriteString("\"")
		for i := range k.Operands {
			op := &k.Operands[i]
			sb.WriteString(", ")
			late := ""
			if op.Late {
				late = "late"
			}
			reg := op.Reg.Name
			if !op.Reg.IsClass {
				reg = "\"" + reg + "\""
			}
			switch op.Kind {
			case AsmOpIn:
				sb.WriteString("in(" + reg + ") " + p.operand(&op.Value))
			case AsmOpOut:
				out := "_"
				if op.HasPlace {
					out = p.place(op.Place)
				}
				sb.WriteString(late + "out(" + reg + ") " + out)
			case AsmOpInOut:
				out := "_"
				if op.HasPlace {
					out = p.place(op.Place)
				}
				sb.WriteString("in" + late + "out(" + reg + ") " + p.operand(&op.Value) + " => " + out)
			case AsmOpConst:
				sb.WriteString("const " + p.constOperand(op.Const))
			case AsmOpSymFn:
				sb.WriteString("sym_fn " + p.constOperand(op.Const))
			case AsmOpSymStatic:
				sb.WriteString("sym_static " + defIdDebug(op.Def))
			case AsmOpLabel:
				sb.WriteString("label " + strconv.Itoa(op.TargetIndex))
			}
		}
		sb.WriteString(", options(" + asmOptionsDebug(k.Options) + "))")
	default:
		base.Bugf("mir: termHead of %T", k)
	}
}

func defIdDebug(d base.DefId) string {
	return fmt.Sprintf("DefId(%d:%d)", d.Krate, d.Index)
}

var asmOptionNames = [...]string{"PURE", "NOMEM", "READONLY", "PRESERVES_FLAGS", "NORETURN", "NOSTACK", "ATT_SYNTAX", "RAW", "MAY_UNWIND"}

// asmOptionsDebug formats options like bitflags' to_writer.
func asmOptionsDebug(o hir.InlineAsmOptions) string {
	var names []string
	for i, n := range asmOptionNames {
		if o&(1<<i) != 0 {
			names = append(names, n)
		}
	}
	if rest := uint16(o) &^ (1<<len(asmOptionNames) - 1); rest != 0 {
		names = append(names, fmt.Sprintf("0x%x", rest))
	}
	return strings.Join(names, " | ")
}

func successorLabels(k TerminatorKind) []string {
	switch k := k.(type) {
	case *Goto:
		return []string{""}
	case *SwitchInt:
		l := make([]string, 0, len(k.Targets.Targets))
		for _, v := range k.Targets.Values {
			l = append(l, v.String())
		}
		return append(l, "otherwise")
	case *Call:
		var l []string
		if k.Target != NoBlock {
			l = append(l, "return")
		}
		if k.Unwind.Kind == UnwindCleanup {
			l = append(l, "unwind")
		}
		return l
	case *Yield:
		if k.Drop != NoBlock {
			return []string{"resume", "drop"}
		}
		return []string{"resume"}
	case *Drop:
		l := []string{"return"}
		if k.Unwind.Kind == UnwindCleanup {
			l = append(l, "unwind")
		}
		if k.Drop != NoBlock {
			l = append(l, "drop")
		}
		return l
	case *Assert:
		if k.Unwind.Kind == UnwindCleanup {
			return []string{"success", "unwind"}
		}
		return []string{"success"}
	case *InlineAsm:
		l := make([]string, 0, len(k.Targets)+1)
		if !k.AsmMacro.Diverges(k.Options) {
			l = append(l, "return")
		}
		for len(l) < len(k.Targets) {
			l = append(l, "label")
		}
		l = l[:len(k.Targets)]
		if k.Unwind.Kind == UnwindCleanup {
			l = append(l, "unwind")
		}
		return l
	}
	return nil
}

func coroutineDesugaring(c ty.CoroutineKind) (plain bool, d ty.CoroutineDesugaring) {
	return c.Tag == ty.PlainCoroutine, c.Desugaring
}

func (p *mirPrinter) assertArgs(sb *strings.Builder, m *AssertKind) {
	a := func() string { return p.operand(&m.A) }
	b := func() string { return p.operand(&m.B) }
	switch m.Kind {
	case AssertBoundsCheck:
		sb.WriteString(`"index out of bounds: the length is {} but the index is {}", ` + a() + ", " + b())
	case AssertOverflowNeg:
		sb.WriteString("\"attempt to negate `{}`, which would overflow\", " + a())
	case AssertDivisionByZero:
		sb.WriteString("\"attempt to divide `{}` by zero\", " + a())
	case AssertRemainderByZero:
		sb.WriteString("\"attempt to calculate the remainder of `{}` with a divisor of zero\", " + a())
	case AssertOverflow:
		switch m.Op {
		case BinAdd:
			sb.WriteString("\"attempt to compute `{} + {}`, which would overflow\", " + a() + ", " + b())
		case BinSub:
			sb.WriteString("\"attempt to compute `{} - {}`, which would overflow\", " + a() + ", " + b())
		case BinMul:
			sb.WriteString("\"attempt to compute `{} * {}`, which would overflow\", " + a() + ", " + b())
		case BinDiv:
			sb.WriteString("\"attempt to compute `{} / {}`, which would overflow\", " + a() + ", " + b())
		case BinRem:
			sb.WriteString("\"attempt to compute the remainder of `{} % {}`, which would overflow\", " + a() + ", " + b())
		case BinShr:
			sb.WriteString("\"attempt to shift right by `{}`, which would overflow\", " + b())
		case BinShl:
			sb.WriteString("\"attempt to shift left by `{}`, which would overflow\", " + b())
		default:
			base.Bugf("mir: %s cannot overflow", m.Op.Name())
		}
	case AssertMisalignedPointerDereference:
		sb.WriteString(`"misaligned pointer dereference: address must be a multiple of {} but is {}", ` + a() + ", " + b())
	case AssertNullPointerDereference:
		sb.WriteString(`"null pointer dereference occurred"`)
	case AssertNullReferenceConstructed:
		sb.WriteString(`"null reference produced"`)
	case AssertInvalidEnumConstruction:
		sb.WriteString(`"trying to construct an enum from an invalid value {}", ` + a())
	case AssertResumedAfterReturn, AssertResumedAfterPanic, AssertResumedAfterDrop:
		sb.WriteString(`"` + ResumedMessage(m.Kind, m.Coroutine) + `"`)
	}
}

// ResumedMessage returns the MIR-printing message of a resumed-after
// assert for a coroutine kind (rustc fmt_assert_args).
func ResumedMessage(k AssertKindTag, c ty.CoroutineKind) string {
	plain, d := coroutineDesugaring(c)
	what := "coroutine"
	if !plain {
		switch d {
		case ty.DesugarAsync:
			what = "`async fn`"
		case ty.DesugarAsyncGen:
			what = "`async gen fn`"
		case ty.DesugarGen:
			what = "`gen fn`"
		}
	}
	switch k {
	case AssertResumedAfterReturn:
		if !plain && d == ty.DesugarGen {
			return "`gen fn` should just keep returning `None` after completion"
		}
		return what + " resumed after completion"
	case AssertResumedAfterPanic:
		if !plain && d == ty.DesugarGen {
			return "`gen fn` should just keep returning `None` after panicking"
		}
		return what + " resumed after panicking"
	}
	if !plain && d == ty.DesugarGen {
		return "`gen fn` resumed after drop"
	}
	return what + " resumed after async drop"
}

func (p *mirPrinter) operand(o *Operand) string {
	switch o.Kind {
	case OpCopy:
		return "copy " + p.place(o.Place)
	case OpMove:
		return "move " + p.place(o.Place)
	case OpConstant:
		return p.constOperand(o.Const)
	}
	return o.Checks.Name()
}

func (p *mirPrinter) place(pl Place) string {
	var sb strings.Builder
	elems := pl.Projection.Slice()
	preFmtProjection(&sb, elems)
	sb.WriteString(pl.Local.String())
	p.postFmtProjection(&sb, elems)
	return sb.String()
}

func preFmtProjection(sb *strings.Builder, elems []PlaceElem) {
	for i := len(elems) - 1; i >= 0; i-- {
		switch elems[i].Kind {
		case ProjOpaqueCast, ProjDowncast, ProjField:
			sb.WriteString("(")
		case ProjDeref:
			sb.WriteString("(*")
		case ProjUnwrapUnsafeBinder:
			sb.WriteString("unwrap_binder!(")
		case ProjPhantomDeref:
			sb.WriteString("reborrow!(")
		}
	}
}

func (p *mirPrinter) postFmtProjection(sb *strings.Builder, elems []PlaceElem) {
	for _, e := range elems {
		switch e.Kind {
		case ProjOpaqueCast:
			sb.WriteString(" as " + p.ty(e.Ty) + ")")
		case ProjDowncast:
			if e.Name != "" {
				sb.WriteString(" as " + e.Name + ")")
			} else {
				sb.WriteString(" as variant#" + strconv.Itoa(int(e.Index)) + ")")
			}
		case ProjDeref, ProjPhantomDeref:
			sb.WriteString(")")
		case ProjField:
			sb.WriteString("." + strconv.Itoa(int(e.Index)) + ": " + p.tyN(e.Ty) + ")")
		case ProjIndex:
			sb.WriteString("[" + e.Local.String() + "]")
		case ProjConstantIndex:
			if e.FromEnd {
				fmt.Fprintf(sb, "[-%d of %d]", e.Offset, e.MinLength)
			} else {
				fmt.Fprintf(sb, "[%d of %d]", e.Offset, e.MinLength)
			}
		case ProjSubslice:
			from, to := e.Offset, e.MinLength
			switch {
			case e.FromEnd && to == 0:
				fmt.Fprintf(sb, "[%d:]", from)
			case e.FromEnd && from == 0:
				fmt.Fprintf(sb, "[:-%d]", to)
			case e.FromEnd:
				fmt.Fprintf(sb, "[%d:-%d]", from, to)
			default:
				fmt.Fprintf(sb, "[%d..%d]", from, to)
			}
		case ProjUnwrapUnsafeBinder:
			sb.WriteString("; " + p.ty(e.Ty) + ")")
		}
	}
}

// castKindDebug formats a cast kind as rustc's Debug.
func castKindDebug(k CastKind) string {
	if k.Kind == CastPointerCoercion {
		src := "AsCast"
		if k.Source == CoercionImplicit {
			src = "Implicit"
		}
		return "PointerCoercion(" + k.Coercion.String() + ", " + src + ")"
	}
	return k.Kind.Name()
}

func (p *mirPrinter) operandList(ops []Operand) []string {
	s := make([]string, len(ops))
	for i := range ops {
		s[i] = p.operand(&ops[i])
	}
	return s
}

// debugTuple formats like Rust's Formatter::debug_tuple.
func debugTuple(name string, fields []string) string {
	if len(fields) == 0 {
		return name
	}
	s := name + "(" + strings.Join(fields, ", ")
	if len(fields) == 1 && name == "" {
		s += ","
	}
	return s + ")"
}

// debugStruct formats like Rust's Formatter::debug_struct.
func debugStruct(name string, names, fields []string) string {
	if len(fields) == 0 {
		return name
	}
	parts := make([]string, len(fields))
	for i := range fields {
		parts[i] = names[i] + ": " + fields[i]
	}
	return name + " { " + strings.Join(parts, ", ") + " }"
}

func (p *mirPrinter) rvalue(rv Rvalue) string {
	switch rv := rv.(type) {
	case *Use:
		if rv.NoRetag {
			return "no_retag " + p.operand(&rv.Operand)
		}
		return p.operand(&rv.Operand)
	case *Repeat:
		return "[" + p.operand(&rv.Operand) + "; " + p.style().Const(p.env, rv.Count) + "]"
	case *Cast:
		return p.untrimmed(func() string {
			return p.operand(&rv.Operand) + " as " + p.tyN(rv.Ty) + " (" + castKindDebug(rv.Kind) + ")"
		})
	case *BinaryOp:
		return rv.Op.Name() + "(" + p.operand(&rv.Lhs) + ", " + p.operand(&rv.Rhs) + ")"
	case *UnaryOp:
		return rv.Op.Name() + "(" + p.operand(&rv.Operand) + ")"
	case *Discriminant:
		return "discriminant(" + p.place(rv.Place) + ")"
	case *ThreadLocalRef:
		return "&/*tls*/ " + p.env.StaticMutability(rv.Def).PrefixStr() + p.style().DefPath(p.env, rv.Def, ty.GenericArgs{})
	case *Ref:
		k := ""
		if rv.Kind == BorrowMut {
			k = "mut "
		}
		return "&" + k + p.place(rv.Place)
	case *Reborrow:
		what := "coerce shared"
		if rv.Mutability == ty.Mut {
			what = "reborrow"
		}
		return p.tyN(rv.Ty) + "(" + what + " " + p.place(rv.Place) + ")"
	case *CopyForDeref:
		return "deref_copy " + p.place(rv.Place)
	case *RawPtr:
		return "&raw " + rv.Kind.PtrStr() + " " + p.place(rv.Place)
	case *Aggregate:
		return p.aggregate(rv)
	case *WrapUnsafeBinder:
		return p.untrimmed(func() string { return "wrap_binder!(" + p.operand(&rv.Operand) + "; " + p.tyN(rv.Ty) + ")" })
	}
	base.Bugf("mir: rvalue %T", rv)
	return ""
}

func (p *mirPrinter) aggregate(rv *Aggregate) string {
	ops := p.operandList(rv.Operands)
	k := rv.Kind
	switch k.Kind {
	case AggArray:
		return "[" + strings.Join(ops, ", ") + "]"
	case AggTuple:
		if len(ops) == 0 {
			return "()"
		}
		return debugTuple("", ops)
	case AggAdt:
		adt := p.env.AdtDef(k.Def)
		v := adt.Variant(int(k.Variant))
		name := p.style().ValuePath(p.env, v.Def, k.Args)
		if !v.HasCtor {
			names := make([]string, len(v.Fields))
			for i := range v.Fields {
				names[i] = v.Fields[i].Name
			}
			if k.ActiveField != NoField {
				names = []string{v.Fields[k.ActiveField].Name}
			}
			return debugStruct(name, names, ops)
		}
		if v.CtorKind == base.CtorConst {
			return name
		}
		return debugTuple(name, ops)
	case AggClosure, AggCoroutineClosure, AggCoroutine:
		// Closures print the span as span_to_diagnostic_string,
		// coroutines as Span's Debug, which appends the syntax context.
		sp := p.env.DefSpan(k.Def)
		name := "{closure@" + p.env.SpanString(sp) + "}"
		if k.Kind == AggCoroutine {
			name = "{coroutine@" + p.env.SpanString(sp) + " (" + sp.Ctxt.String() + ")}"
		}
		names := p.env.ClosureCaptureNames(k.Def)
		if len(names) != len(ops) {
			names = make([]string, len(ops))
			for i := range names {
				names[i] = strconv.Itoa(i)
			}
		}
		return debugStruct(name, names, ops)
	case AggRawPtr:
		return "*" + k.Mutbl.PtrStr() + " " + p.tyN(k.Ty) + " from " + debugTuple("", ops)
	}
	base.Bugf("mir: aggregate kind %d", k.Kind)
	return ""
}

func (p *mirPrinter) constOperand(c *ConstOperand) string {
	s := p.constant(c.Const)
	if c.Ty().Kind() == ty.FnDef {
		return s
	}
	return "const " + s
}

func (p *mirPrinter) constant(c Const) string {
	switch c.Kind {
	case ConstTy:
		return p.style().ConstTyped(p.env, c.TyConst)
	case ConstUnevaluated:
		s := ty.NoTrimmedStyle.ValuePath(p.env, c.Uneval.Def, c.Uneval.Args)
		if pr, ok := c.Uneval.Promoted.Get(); ok {
			s += "::" + pr.String()
		}
		return s
	}
	return p.constValue(c.Val, c.Ty)
}

func (p *mirPrinter) memory(id AllocId) *Allocation {
	if a, ok := p.env.TryGetGlobalAlloc(id); ok && a.Kind == GlobalMemory {
		return a.Memory
	}
	return nil
}

// sliceBytes returns the bytes of a `&str`/`&[u8]` constant (rustc
// try_get_slice_bytes_for_diagnostics).
func (p *mirPrinter) sliceBytes(v ConstValue) ([]byte, bool) {
	var id AllocId
	var start, n uint64
	switch v.Kind {
	case ConstValSlice:
		id, n = v.AllocId, v.Meta
	case ConstValIndirect:
		a := p.memory(v.AllocId)
		if a == nil || a.Size() < v.Offset+2*PointerSize {
			return nil, false
		}
		prov, ok := a.Provenance.GetPtr(v.Offset)
		n = binary.LittleEndian.Uint64(a.Bytes[v.Offset+PointerSize:])
		if n == 0 {
			return []byte{}, true
		}
		if !ok {
			return nil, false
		}
		id, start = prov.AllocId(), binary.LittleEndian.Uint64(a.Bytes[v.Offset:])
	default:
		return nil, false
	}
	a := p.memory(id)
	if a == nil || start+n > a.Size() {
		return nil, false
	}
	return a.Bytes[start : start+n], true
}

func (p *mirPrinter) allBytesUninit(v ConstValue) bool {
	if v.Kind != ConstValIndirect {
		return false
	}
	a := p.memory(v.AllocId)
	if a == nil || a.Size() == 0 {
		return false
	}
	ok, s, e := a.Init.IsRangeInit(0, a.Size())
	return !ok && s == 0 && e == a.Size()
}

func (p *mirPrinter) constValue(v ConstValue, t *ty.Ty) string {
	if p.allBytesUninit(v) {
		return "<uninit>"
	}
	switch t.Kind() {
	case ty.Ref:
		inner := t.Elem()
		if inner.Kind() == ty.Str {
			if b, ok := p.sliceBytes(v); ok {
				return rustDebugString(string(b))
			}
		}
		if inner.Kind() == ty.Slice && inner.Elem() == ty.Types.U8 {
			if b, ok := p.sliceBytes(v); ok {
				return byteStr(b)
			}
		}
	case ty.Array:
		if v.Kind == ConstValIndirect && t.Elem() == ty.Types.U8 {
			if n, ok := t.ArrayLen().TryToTargetUsize(); ok {
				if a := p.memory(v.AllocId); a != nil && v.Offset+n <= a.Size() {
					return "*" + byteStr(a.Bytes[v.Offset:v.Offset+n])
				}
			}
		}
	}
	switch t.Kind() {
	case ty.Array, ty.Tuple, ty.Adt:
		if t.Flags()&ty.HasParam == 0 {
			if variant, fields, ftys, ok := p.env.DestructureConst(v, t); ok {
				return p.destructured(t, variant, fields, ftys)
			}
		}
	}
	switch v.Kind {
	case ConstValScalar:
		return p.scalar(v.Scalar, t)
	case ConstValZeroSized:
		if t.Kind() == ty.FnDef {
			return p.style().ValuePath(p.env, t.DefId(), t.Args())
		}
	}
	return p.constValueDebug(v) + ": " + p.ty(t)
}

// constValueDebug formats a value as rustc's derived Debug.
func (p *mirPrinter) constValueDebug(v ConstValue) string {
	switch v.Kind {
	case ConstValScalar:
		return "Scalar(" + scalarDebug(v.Scalar) + ")"
	case ConstValZeroSized:
		return "ZeroSized"
	case ConstValSlice:
		return fmt.Sprintf("Slice { alloc_id: %v, meta: %d }", v.AllocId, v.Meta)
	}
	return fmt.Sprintf("Indirect { alloc_id: %v, offset: Size(%d bytes) }", v.AllocId, v.Offset)
}

func scalarDebug(s Scalar) string {
	if s.IsPtr {
		return pointerDebug(s.Ptr)
	}
	if s.Int.Size() == 0 {
		return "<ZST>"
	}
	return fmt.Sprintf("0x%0*s", int(s.Int.Size())*2, s.Int.Data().Big().Text(16))
}

func pointerDebug(ptr Pointer) string {
	s := ptr.Prov.AllocId().String()
	if ptr.Offset > 0 {
		s += fmt.Sprintf("+0x%x", ptr.Offset)
	}
	if ptr.Prov.Immutable() {
		s += "<imm>"
	}
	return s
}

func (p *mirPrinter) destructured(t *ty.Ty, variant VariantIdx, fields []ConstValue, ftys []*ty.Ty) string {
	sep := func() string {
		parts := make([]string, len(fields))
		for i := range fields {
			parts[i] = p.constValue(fields[i], ftys[i])
		}
		return strings.Join(parts, ", ")
	}
	switch t.Kind() {
	case ty.Array:
		return "[" + sep() + "]"
	case ty.Tuple:
		if len(fields) == 1 {
			return "(" + sep() + ",)"
		}
		return "(" + sep() + ")"
	}
	adt := t.AdtDef()
	if len(adt.Variants) == 0 {
		return "{unreachable(): " + p.ty(t) + "}"
	}
	v := adt.Variant(int(variant))
	name := p.style().ValuePath(p.env, v.Def, t.Args())
	if !v.HasCtor {
		parts := make([]string, len(fields))
		for i := range fields {
			parts[i] = v.Fields[i].Name + ": " + p.constValue(fields[i], ftys[i])
		}
		// rustc writes these braces with write_str, so they come out
		// doubled: `S {{ a: 1_i32 }}`.
		return name + " {{ " + strings.Join(parts, ", ") + " }}"
	}
	if v.CtorKind == base.CtorConst {
		return name
	}
	return name + "(" + sep() + ")"
}

func (p *mirPrinter) scalar(s Scalar, t *ty.Ty) string {
	if !s.IsPtr {
		if t.Kind() == ty.Float {
			ft := t.FloatTy()
			v := FormatFloat(s.Int.Data().Lo, s.Int.Data().Hi, ft)
			if v == "inf" || v == "-inf" || v == "NaN" {
				return v + "_" + ft.Name()
			}
			return v + ft.Name()
		}
		return p.style().ScalarInt(p.env, s.Int, t)
	}
	ptr := s.Ptr
	switch t.Kind() {
	case ty.Ref:
		inner := t.Elem()
		if inner.Kind() == ty.Array && inner.Elem() == ty.Types.U8 {
			if n, ok := inner.ArrayLen().TryToTargetUsize(); ok {
				a, found := p.env.TryGetGlobalAlloc(ptr.Prov.AllocId())
				switch {
				case !found:
					return "<dangling pointer>"
				case a.Kind == GlobalMemory:
					if ptr.Offset+n <= a.Memory.Size() {
						return byteStr(a.Memory.Bytes[ptr.Offset : ptr.Offset+n])
					}
					return "<too short allocation>"
				case a.Kind == GlobalStatic:
					return "<static(" + defIdDebug(a.Def) + ")>"
				case a.Kind == GlobalFunction:
					return "<function>"
				case a.Kind == GlobalVTable:
					return "<vtable>"
				}
				return "<typeid>"
			}
		}
	case ty.FnPtr:
		if a, ok := p.env.TryGetGlobalAlloc(ptr.Prov.AllocId()); ok && a.Kind == GlobalFunction {
			return "{" + p.style().ValuePath(p.env, a.Instance.DefId(), a.Instance.Args) + " as " + p.ty(t) + "}"
		}
	}
	return "{" + pointerDebug(ptr) + ": " + p.ty(t) + "}"
}

// byteStr formats bytes as a Rust byte string literal (escape_ascii).
func byteStr(b []byte) string {
	var sb strings.Builder
	sb.WriteString(`b"`)
	for _, c := range b {
		switch {
		case c == '\t':
			sb.WriteString(`\t`)
		case c == '\r':
			sb.WriteString(`\r`)
		case c == '\n':
			sb.WriteString(`\n`)
		case c == '\\':
			sb.WriteString(`\\`)
		case c == '\'':
			sb.WriteString(`\'`)
		case c == '"':
			sb.WriteString(`\"`)
		case c >= 0x20 && c < 0x7f:
			sb.WriteByte(c)
		default:
			fmt.Fprintf(&sb, `\x%02x`, c)
		}
	}
	sb.WriteString(`"`)
	return sb.String()
}

// rustDebugString formats s (lossily decoded) as Rust's str Debug.
func rustDebugString(s string) string {
	var sb strings.Builder
	sb.WriteByte('"')
	for len(s) > 0 {
		r, n := utf8.DecodeRuneInString(s)
		s = s[n:]
		switch r {
		case '\t':
			sb.WriteString(`\t`)
		case '\r':
			sb.WriteString(`\r`)
		case '\n':
			sb.WriteString(`\n`)
		case '\\':
			sb.WriteString(`\\`)
		case '"':
			sb.WriteString(`\"`)
		case 0:
			sb.WriteString(`\0`)
		default:
			if escapedInDebug(r) {
				fmt.Fprintf(&sb, `\u{%x}`, r)
			} else {
				sb.WriteRune(r)
			}
		}
	}
	sb.WriteByte('"')
	return sb.String()
}

// writeAllocations prints the allocations reachable from the body's
// constants (rustc write_allocations).
func (p *mirPrinter) writeAllocations() {
	seen := map[AllocId]bool{}
	var ids []AllocId
	coll := &allocCollector{f: func(id AllocId) {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}}
	WalkBody(coll, p.b)
	slices.Sort(ids)
	todo := slices.Clone(ids)
	for len(todo) > 0 {
		id := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		track := func(a *Allocation) {
			ptrs := a.Provenance.Ptrs
			for i := len(ptrs) - 1; i >= 0; i-- {
				if nid := ptrs[i].Prov.AllocId(); !seen[nid] {
					seen[nid] = true
					todo = append(todo, nid)
				}
			}
			p.WriteString(displayAllocation(a))
		}
		p.WriteString("\n" + id.String())
		ga, ok := p.env.TryGetGlobalAlloc(id)
		switch {
		case !ok:
			p.WriteString(" (deallocated)")
		case ga.Kind == GlobalFunction:
			p.WriteString(" (fn: " + p.style().Instance(p.env, ga.Instance) + ")")
		case ga.Kind == GlobalVTable:
			p.WriteString(" (vtable: impl " + p.ty(ty.NewDynamic(ga.Preds)) + " for " + p.ty(ga.Ty) + ")")
		case ga.Kind == GlobalTypeId:
			p.WriteString(" (typeid for " + p.ty(ga.Ty) + ")")
		case ga.Kind == GlobalStatic && !p.env.IsForeignItem(ga.Def):
			p.WriteString(" (static: " + p.style().DefPath(p.env, ga.Def, ty.GenericArgs{}))
			if p.b.Phase <= PhaseRuntimePostCleanup && p.isConstContext() {
				p.WriteString(")")
			} else if a, ok := p.env.EvalStaticInitializer(ga.Def); ok {
				p.WriteString(", ")
				track(a)
			} else {
				p.WriteString(", error during initializer evaluation)")
			}
		case ga.Kind == GlobalStatic:
			p.WriteString(" (extern static: " + p.style().DefPath(p.env, ga.Def, ty.GenericArgs{}) + ")")
		default:
			p.WriteString(" (")
			track(ga.Memory)
		}
		p.WriteString("\n")
	}
}

func (p *mirPrinter) isConstContext() bool {
	if p.b.Source.Instance.Tag != ty.InstItem {
		return false
	}
	switch p.env.DefKind(p.b.Source.DefId()) {
	case base.DefConst, base.DefAssocConst, base.DefStatic, base.DefAnonConst, base.DefInlineConst:
		return true
	}
	return false
}

type allocCollector struct {
	VisitorBase
	f func(AllocId)
}

func (c *allocCollector) VisitConstOperand(k *ConstOperand, _ Location) {
	if k.Const.Kind != ConstVal {
		return
	}
	v := k.Const.Val
	switch v.Kind {
	case ConstValScalar:
		if v.Scalar.IsPtr {
			c.f(v.Scalar.Ptr.Prov.AllocId())
		}
	case ConstValSlice, ConstValIndirect:
		c.f(v.AllocId)
	}
}

const bytesPerLine = 16

// displayAllocation formats `size: N, align: A) { <hex dump> }` (rustc
// display_allocation).
func displayAllocation(a *Allocation) string {
	var w strings.Builder
	fmt.Fprintf(&w, "size: %d, align: %d)", a.Size(), a.Align)
	if a.Size() == 0 {
		w.WriteString(" {}")
		return w.String()
	}
	w.WriteString(" {\n")
	writeAllocationBytes(&w, a, indent)
	w.WriteString("}")
	return w.String()
}

func hexNumberLength(x uint64) int {
	if x == 0 {
		return 1
	}
	n := 0
	for ; x > 0; x /= 16 {
		n++
	}
	return n
}

// center pads s to width with fill like Rust's `{:─^w}`.
func center(s string, width int, fill string) string {
	n := utf8.RuneCountInString(s)
	if n >= width {
		return s
	}
	pad := width - n
	left := pad / 2
	return strings.Repeat(fill, left) + s + strings.Repeat(fill, pad-left)
}

func writeAllocationEndline(w *strings.Builder, ascii string) {
	for range bytesPerLine - utf8.RuneCountInString(ascii) {
		w.WriteString("   ")
	}
	w.WriteString(" │ " + ascii + "\n")
}

func writeAllocationBytes(w *strings.Builder, a *Allocation, prefix string) {
	size := a.Size()
	posWidth := hexNumberLength(size)
	newline := func(lineStart uint64, ascii string) uint64 {
		writeAllocationEndline(w, ascii)
		lineStart += bytesPerLine
		fmt.Fprintf(w, "%s0x%0*x │ ", prefix, posWidth, lineStart)
		return lineStart
	}
	if size > bytesPerLine {
		fmt.Fprintf(w, "%s0x%0*x │ ", prefix, posWidth, 0)
	} else {
		w.WriteString(prefix)
	}
	var i, lineStart uint64
	var ascii strings.Builder
	const ptrSize = PointerSize
	provWidth := func(bytes uint64) int { return int(bytes) * 3 }
	for i < size {
		if i != lineStart {
			w.WriteString(" ")
		}
		if prov, ok := a.Provenance.GetPtr(i); ok {
			off := binary.LittleEndian.Uint64(a.Bytes[i : i+ptrSize])
			target := pointerDebug(Pointer{Prov: prov, Offset: off})
			if len(target) > provWidth(ptrSize-1) {
				target = strings.Replace(target, "alloc", "a", 1)
			}
			oversized := func(width int) {
				if len(target) > width {
					target += fmt.Sprintf(" (%d ptr bytes)", ptrSize)
				}
			}
			if (i-lineStart)+ptrSize > bytesPerLine {
				remainder := bytesPerLine - (i - lineStart)
				overflow := ptrSize - remainder
				remW := provWidth(remainder) - 2
				ovW := provWidth(overflow-1) + 1
				ascii.WriteString("╾")
				for range remainder - 1 {
					ascii.WriteString("─")
				}
				if ovW > remW && ovW >= len(target) {
					w.WriteString("╾" + strings.Repeat("─", remW))
					lineStart = newline(lineStart, ascii.String())
					ascii.Reset()
					w.WriteString(center(target, ovW, "─") + "╼")
				} else {
					oversized(remW)
					w.WriteString("╾" + center(target, remW, "─"))
					lineStart = newline(lineStart, ascii.String())
					w.WriteString(strings.Repeat("─", ovW) + "╼")
					ascii.Reset()
				}
				for range overflow - 1 {
					ascii.WriteString("─")
				}
				ascii.WriteString("╼")
				i += ptrSize
				continue
			}
			pw := provWidth(ptrSize - 1)
			oversized(pw)
			ascii.WriteString("╾")
			w.WriteString("╾" + center(target, pw, "─") + "╼")
			for range ptrSize - 2 {
				ascii.WriteString("─")
			}
			ascii.WriteString("╼")
			i += ptrSize
		} else if frag, ok := a.Provenance.byteFrag(i); ok {
			ascii.WriteString("━")
			fmt.Fprintf(w, "╾%02x%s (ptr fragment %d)╼", a.Bytes[i], strings.Replace(frag.Prov.AllocId().String(), "alloc", "a", 1), frag.Idx)
			i++
		} else if a.Init.Get(i) {
			c := a.Bytes[i]
			fmt.Fprintf(w, "%02x", c)
			if c < 0x20 || c >= 0x7f {
				ascii.WriteByte('.')
			} else {
				ascii.WriteByte(c)
			}
			i++
		} else {
			w.WriteString("__")
			ascii.WriteString("░")
			i++
		}
		if i == lineStart+bytesPerLine && i != size {
			lineStart = newline(lineStart, ascii.String())
			ascii.Reset()
		}
	}
	writeAllocationEndline(w, ascii.String())
}

func (p *ProvenanceMap) byteFrag(offset uint64) (PointerFrag, bool) {
	for _, f := range p.Bytes {
		if f.Offset == offset {
			return f, true
		}
	}
	return PointerFrag{}, false
}
