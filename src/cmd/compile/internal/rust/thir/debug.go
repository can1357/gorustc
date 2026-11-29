package thir

import (
	"slices"
	"strconv"
	"strings"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/ty"
)

// TyDebug renders t like rustc's `impl Debug for Ty` (rustc_type_ir
// ty_kind.rs, under with_no_trimmed_paths): ADTs by untrimmed path,
// parameters as `T/#0`, consts with type suffixes, FnDef/Closure/... as
// `FnDef(DefId(..), [args])`. Regions are not modelled: references and
// ADT lifetime parameters print rustc's `'{erased}`, other regions and the
// `Binder { value: .., bound_vars: [..] }` wrappers rustc prints are
// absent. def renders DefIds.
func TyDebug(env ty.PrintEnv, def func(base.DefId) string, t *ty.Ty) string {
	d := tyDebugger{env: env, def: def}
	d.ty(t)
	return d.b.String()
}

// ConstDebug renders c like rustc's `impl Debug for Const` (values with
// their type suffix, `4_usize`).
func ConstDebug(env ty.PrintEnv, def func(base.DefId) string, c *ty.Const) string {
	d := tyDebugger{env: env, def: def}
	d.konst(c)
	return d.b.String()
}

type tyDebugger struct {
	env ty.PrintEnv
	def func(base.DefId) string
	b   strings.Builder
}

func (d *tyDebugger) s(s string) { d.b.WriteString(s) }

func (d *tyDebugger) defId(id base.DefId) {
	if d.def != nil {
		d.s(d.def(id))
		return
	}
	d.s(id.String())
}

// args writes `[a, b]` (Debug of a GenericArgs list), skipping nothing:
// the model has no lifetime args.
func (d *tyDebugger) args(a ty.GenericArgs) {
	d.s("[")
	for i, g := range a.Slice() {
		if i > 0 {
			d.s(", ")
		}
		d.arg(g)
	}
	d.s("]")
}

func (d *tyDebugger) arg(g ty.GenericArg) {
	switch {
	case g.IsType():
		d.ty(g.Ty())
	case g.IsConst():
		d.konst(g.Const())
	}
}

func (d *tyDebugger) tuple(name string, def base.DefId, a ty.GenericArgs) {
	d.s(name + "(")
	d.defId(def)
	d.s(", ")
	d.args(a)
	d.s(")")
}

func (d *tyDebugger) ty(t *ty.Ty) {
	switch t.Kind() {
	case ty.Bool:
		d.s("bool")
	case ty.Char:
		d.s("char")
	case ty.Int:
		d.s(t.IntTy().Name())
	case ty.Uint:
		d.s(t.UintTy().Name())
	case ty.Float:
		d.s(t.FloatTy().Name())
	case ty.Str:
		d.s("str")
	case ty.Never:
		d.s("!")
	case ty.Adt:
		// Erased lifetime args print as `'{erased}` before the others.
		did := t.AdtDef().Did
		// The path printed with the real args (visible re-export paths
		// need them), cut before its generic args.
		path := ty.NoTrimmedStyle.DefPath(d.env, did, t.Args())
		if strings.HasSuffix(path, ">") {
			depth := 0
			for i := len(path) - 1; i > 0; i-- {
				switch {
				case path[i] == '>' && path[i-1] != '-':
					depth++
				case path[i] == '<':
					depth--
				}
				if depth == 0 {
					path = path[:i]
					break
				}
			}
		}
		d.s(path)
		var parts []string
		if d.env != nil {
			for range d.env.GenericsOf(did).OwnLifetimes {
				parts = append(parts, "'{erased}")
			}
		}
		if len(parts) > 0 || t.Args().Len() > 0 {
			d.s("<" + strings.Join(parts, ", "))
			for i, g := range t.Args().Slice() {
				if i > 0 || len(parts) > 0 {
					d.s(", ")
				}
				d.arg(g)
			}
			d.s(">")
		}
	case ty.Foreign:
		d.s("Foreign(")
		d.defId(t.DefId())
		d.s(")")
	case ty.Array:
		d.s("[")
		d.ty(t.Elem())
		d.s("; ")
		d.konst(t.ArrayLen())
		d.s("]")
	case ty.Pat:
		d.s("pattern_type!(")
		d.ty(t.Elem())
		d.s(" is ")
		// The pattern prints as in Display after `is`.
		full := ty.Print(d.env, t)
		if i := strings.Index(full, " is "); i >= 0 {
			d.s(strings.TrimSuffix(full[i+len(" is "):], ")"))
		}
		d.s(")")
	case ty.Slice:
		d.s("[")
		d.ty(t.Elem())
		d.s("]")
	case ty.RawPtr:
		d.s("*" + t.Mutbl().PtrStr() + " ")
		d.ty(t.Elem())
	case ty.Ref:
		d.s("&'{erased} " + t.Mutbl().PrefixStr())
		d.ty(t.Elem())
	case ty.FnDef:
		d.tuple("FnDef", t.DefId(), t.Args())
	case ty.FnPtr:
		d.fnSig(t.FnSig())
	case ty.Dynamic:
		d.s("dyn [")
		// rustc orders auto traits by DefPathHash, which is not computed;
		// print them sorted by path (thir.txt sorts rustc's the same way).
		preds := slices.Clone(t.Preds().Slice())
		path := func(p ty.ExistentialPredicate) string { return ty.PrintDefPath(d.env, p.Def, ty.GenericArgs{}) }
		slices.SortStableFunc(preds, func(a, b ty.ExistentialPredicate) int {
			if a.Kind != ty.ExAutoTrait || b.Kind != ty.ExAutoTrait {
				return 0
			}
			return strings.Compare(path(a), path(b))
		})
		for i, p := range preds {
			if i > 0 {
				d.s(", ")
			}
			d.existential(p)
		}
		d.s("]")
	case ty.Closure:
		d.tuple("Closure", t.DefId(), t.Args())
	case ty.CoroutineClosure:
		d.tuple("CoroutineClosure", t.DefId(), t.Args())
	case ty.Coroutine:
		d.tuple("Coroutine", t.DefId(), t.Args())
	case ty.CoroutineWitness:
		d.tuple("CoroutineWitness", t.DefId(), t.Args())
	case ty.Tuple:
		fs := t.TupleFields().Slice()
		d.s("(")
		for i, f := range fs {
			if i > 0 {
				d.s(", ")
			}
			d.ty(f)
		}
		if len(fs) == 1 {
			d.s(",")
		}
		d.s(")")
	case ty.Alias:
		// Aliases left in THIR types are rigid (is_rigid = Yes).
		a := t.Alias()
		d.s("Alias(Yes, Alias { kind: " + a.Kind.String() + " { def_id: ")
		d.defId(a.Def)
		d.s(" }, args: ")
		d.args(a.Args)
		d.s(", .. })")
	case ty.Param:
		p := t.ParamTy()
		d.s(p.Name + "/#" + strconv.Itoa(int(p.Index)))
	case ty.Infer:
		v := t.InferTy()
		n := strconv.Itoa(int(v.Index))
		switch v.Kind {
		case ty.TyVar:
			d.s("?" + n + "t")
		case ty.IntVar:
			d.s("?" + n + "i")
		case ty.FloatVar:
			d.s("?" + n + "f")
		case ty.FreshTy:
			d.s("FreshTy(" + n + ")")
		case ty.FreshIntTy:
			d.s("FreshIntTy(" + n + ")")
		case ty.FreshFloatTy:
			d.s("FreshFloatTy(" + n + ")")
		}
	case ty.Error:
		d.s("{type error}")
	default:
		d.s(ty.Print(d.env, t))
	}
}

// fnSig is rustc's `impl Debug for FnSig`.
func (d *tyDebugger) fnSig(sig *ty.FnSig) {
	d.s(sig.Safety().PrefixStr())
	if sig.Abi() != ty.AbiRust {
		d.s("extern \"" + abiDebug(sig.Abi()) + "\" ")
	}
	d.s("fn(")
	splat, hasSplat := sig.Splatted()
	ins := sig.Inputs()
	for i, in := range ins {
		if i > 0 {
			d.s(", ")
		}
		if hasSplat && i == splat {
			d.s("#[rustc_splat] ")
		}
		d.ty(in)
	}
	if sig.CVariadic() {
		if len(ins) == 0 {
			d.s("...")
		} else {
			d.s(", ...")
		}
	}
	d.s(")")
	if out := sig.Output(); out.Kind() != ty.Tuple || out.TupleFields().Len() != 0 {
		d.s(" -> ")
		d.ty(out)
	}
}

// existential renders one existential predicate of a dyn type: the
// principal trait by its Display path, auto traits by DefId, projections
// by their Display form.
func (d *tyDebugger) existential(p ty.ExistentialPredicate) {
	switch p.Kind {
	case ty.ExTrait:
		// Existential args omit Self; print with a placeholder self type.
		args := append([]ty.GenericArg{ty.TypeArg(ty.NewTup())}, p.Args.Slice()...)
		d.s("Trait(")
		d.s(ty.PrintTraitPath(d.env, ty.NewTraitRef(p.Def, args...)))
		d.s(")")
	case ty.ExAutoTrait:
		d.s("AutoTrait(")
		d.defId(p.Def)
		d.s(")")
	default:
		// rustc's derived-style Debug of ExistentialProjection.
		d.s("Projection(ExistentialProjection { def_id: ")
		d.defId(p.Def)
		d.s(", args: ")
		d.args(p.Args)
		d.s(", term: ")
		if t := p.Term.Ty(); t != nil {
			d.s("Term::Ty(")
			d.ty(t)
		} else if c := p.Term.Const(); c != nil {
			d.s("Term::Const(")
			d.konst(c)
		}
		d.s("), .. })")
	}
}

// konst is rustc's `impl Debug for ConstKind`: parameters as `N/#0`,
// values like ty::Value Display (pretty_print_const_valtree with print_ty:
// integers get their type suffix).
func (d *tyDebugger) konst(c *ty.Const) {
	switch c.Kind() {
	case ty.ConstParam:
		p := c.ParamConst()
		d.s(p.Name + "/#" + strconv.Itoa(int(p.Index)))
		return
	case ty.ConstValue:
		if k := c.Ty().Kind(); k == ty.Str || k == ty.Slice {
			// pretty_print_const_valtree's fallback for values it cannot
			// print (unsized str/slice values): `{valtree:?}: {ty}`.
			d.s(ValTreeDebug(d.env, d.def, c.ValTree()) + ": " + ty.Display(d.env, c.Ty()))
			return
		}
		s := ty.PrintConst(d.env, c)
		if t := c.Ty(); (t.Kind() == ty.Int || t.Kind() == ty.Uint) && !strings.Contains(s, "::") {
			s += "_" + ty.Print(d.env, t)
		}
		d.s(s)
		return
	case ty.ConstError:
		d.s("{const error}")
		return
	}
	d.s(ty.PrintConst(d.env, c))
}

// abiDebug is rustc's derived Debug of ExternAbi.
func abiDebug(a ty.Abi) string {
	unwind := func(name string, u bool) string { return name + " { unwind: " + strconv.FormatBool(u) + " }" }
	switch a {
	case ty.AbiC, ty.AbiCUnwind:
		return unwind("C", a == ty.AbiCUnwind)
	case ty.AbiSystem, ty.AbiSystemUnwind:
		return unwind("System", a == ty.AbiSystemUnwind)
	case ty.AbiAapcs, ty.AbiAapcsUnwind:
		return unwind("Aapcs", a == ty.AbiAapcsUnwind)
	case ty.AbiCdecl, ty.AbiCdeclUnwind:
		return unwind("Cdecl", a == ty.AbiCdeclUnwind)
	case ty.AbiStdcall, ty.AbiStdcallUnwind:
		return unwind("Stdcall", a == ty.AbiStdcallUnwind)
	case ty.AbiFastcall, ty.AbiFastcallUnwind:
		return unwind("Fastcall", a == ty.AbiFastcallUnwind)
	case ty.AbiVectorcall, ty.AbiVectorcallUnwind:
		return unwind("Vectorcall", a == ty.AbiVectorcallUnwind)
	case ty.AbiThiscall, ty.AbiThiscallUnwind:
		return unwind("Thiscall", a == ty.AbiThiscallUnwind)
	case ty.AbiWin64, ty.AbiWin64Unwind:
		return unwind("Win64", a == ty.AbiWin64Unwind)
	case ty.AbiSysV64, ty.AbiSysV64Unwind:
		return unwind("SysV64", a == ty.AbiSysV64Unwind)
	}
	return map[ty.Abi]string{
		ty.AbiRust: "Rust", ty.AbiRustCall: "RustCall", ty.AbiRustCold: "RustCold",
		ty.AbiRustInvalid: "RustInvalid", ty.AbiRustPreserveNone: "RustPreserveNone",
		ty.AbiRustTail: "RustTail", ty.AbiLlvmIntrinsic: "LlvmIntrinsic", ty.AbiCustom: "Custom",
		ty.AbiEfiApi: "EfiApi", ty.AbiSwift: "Swift", ty.AbiCmseNonSecureCall: "CmseNonSecureCall",
		ty.AbiCmseNonSecureEntry: "CmseNonSecureEntry", ty.AbiGpuKernel: "GpuKernel",
		ty.AbiPtxKernel: "PtxKernel", ty.AbiAvrInterrupt: "AvrInterrupt",
		ty.AbiAvrNonBlockingInterrupt: "AvrNonBlockingInterrupt", ty.AbiMsp430Interrupt: "Msp430Interrupt",
		ty.AbiRiscvInterruptM: "RiscvInterruptM", ty.AbiRiscvInterruptS: "RiscvInterruptS",
		ty.AbiX86Interrupt: "X86Interrupt",
	}[a]
}

// ValTreeDebug renders a value tree like rustc's Debug of ValTreeKind:
// leaves as `Leaf(0x..)` (ScalarInt Debug: hex, two digits per byte),
// aggregates as `Branch([..])` of their element consts' Debug.
func ValTreeDebug(env ty.PrintEnv, def func(base.DefId) string, v ty.ValTree) string {
	if v.IsLeaf() {
		l := v.Leaf()
		h := l.Data().Big().Text(16)
		return "Leaf(0x" + strings.Repeat("0", max(0, 2*int(l.Size())-len(h))) + h + ")"
	}
	parts := make([]string, len(v.Branch()))
	for i, c := range v.Branch() {
		parts[i] = ConstDebug(env, def, c)
	}
	return "Branch([" + strings.Join(parts, ", ") + "])"
}
