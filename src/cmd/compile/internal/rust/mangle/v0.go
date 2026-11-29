package mangle

import (
	"strconv"
	"sync"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/ty"
)

// The v0 mangling scheme (RFC 2603), ported from rustc's v0.rs. gorustc's
// types carry no regions: every region rustc would print is erased (`L_`
// for trait objects, nothing for references and argument lists), and
// higher-ranked fn pointers and trait objects lose their `G` binders.

// pathKey identifies a printed path for backreferences.
type pathKey struct {
	def  base.DefId
	args ty.GenericArgs
}

// v0Mangler is rustc's V0SymbolMangler: the output buffer and the start
// offsets of the paths, types and consts printed so far, for
// backreferences.
type v0Mangler struct {
	tcx *middle.Ctxt
	out []byte
	// startOffset is the length of the prefix (`_R`) backreference
	// positions are relative to.
	startOffset int
	// exportable omits the crate disambiguators.
	exportable bool
	paths      offsetCache[pathKey]
	types      offsetCache[*ty.Ty]
	consts     offsetCache[*ty.Const]
}

// offsetCache maps printed entities to their start offsets. Symbols
// rarely hold more than a few dozen entities, so it searches a slice and
// switches to a map only beyond smallCacheMax entries.
type offsetCache[K comparable] struct {
	keys []K
	offs []int
	m    map[K]int
}

const smallCacheMax = 32

func (c *offsetCache[K]) get(k K) (int, bool) {
	if c.m != nil {
		i, ok := c.m[k]
		return i, ok
	}
	for i := range c.keys {
		if c.keys[i] == k {
			return c.offs[i], true
		}
	}
	return 0, false
}

func (c *offsetCache[K]) put(k K, off int) {
	if c.m != nil {
		c.m[k] = off
		return
	}
	c.keys = append(c.keys, k)
	c.offs = append(c.offs, off)
	if len(c.keys) > smallCacheMax {
		c.m = make(map[K]int, 2*len(c.keys))
		for i := range c.keys {
			c.m[c.keys[i]] = c.offs[i]
		}
	}
}

func (c *offsetCache[K]) reset() {
	clear(c.keys)
	c.keys = c.keys[:0]
	c.offs = c.offs[:0]
	c.m = nil
}

var manglerPool = sync.Pool{New: func() any { return new(v0Mangler) }}

func newMangler(tcx *middle.Ctxt, prefix string, exportable bool) *v0Mangler {
	m := manglerPool.Get().(*v0Mangler)
	m.tcx = tcx
	m.out = append(m.out[:0], prefix...)
	m.startOffset = len(prefix)
	m.exportable = exportable
	return m
}

// finish returns the output and recycles m.
func (m *v0Mangler) finish() string {
	s := string(m.out)
	m.finishDiscard()
	return s
}

// finishDiscard recycles m without producing a string.
func (m *v0Mangler) finishDiscard() {
	m.tcx = nil
	m.paths.reset()
	m.types.reset()
	m.consts.reset()
	if cap(m.out) > 1<<16 {
		m.out = nil
	}
	manglerPool.Put(m)
}

// mangleV0 is rustc's v0::mangle.
func mangleV0(tcx *middle.Ctxt, inst ty.Instance, instantiating base.CrateNum, hasInstantiating, exportable bool) string {
	def := inst.DefId()
	args := middle.NormalizeErasingRegionsOf(tcx, ty.FullyMonomorphized, inst.Args)
	m := newMangler(tcx, "_R", exportable)

	// Shims that can coexist with a non-shim instance get a
	// `::{shim:<kind>#0}` suffix.
	shimKind := ""
	switch inst.Def.Tag {
	case ty.InstThreadLocalShim:
		shimKind = "tls"
	case ty.InstVTableShim:
		shimKind = "vtable"
	case ty.InstReifyShim:
		switch inst.Def.Reify {
		case ty.ReifyUnspecified:
			shimKind = "reify"
		case ty.ReifyFnPtr:
			shimKind = "reify_fnptr"
		case ty.ReifyVtable:
			shimKind = "reify_vtable"
		}
	case ty.InstConstructCoroutineInClosureShim:
		// rustc names these inverted (by-ref receiver: "by_move").
		if inst.Def.Flag {
			shimKind = "by_move"
		} else {
			shimKind = "by_ref"
		}
	case ty.InstFutureDropPollShim:
		shimKind = "drop"
	}

	switch {
	case inst.Def.Tag == ty.InstAsyncDropGlue:
		cor := inst.Def.Ty
		if cor == nil || cor.Kind() != ty.Coroutine {
			base.Bugf("mangle: async drop glue of non-coroutine %v", cor)
		}
		dropTy := cor.Args().At(0).ExpectTy()
		m.printDefPath(def, ty.NewArgs(ty.TypeArg(dropTy)))
	case shimKind != "":
		m.out = append(m.out, 'N', 'S')
		m.printDefPath(def, args)
		m.pushDisambiguator(0)
		m.pushIdent(shimKind)
	default:
		m.printDefPath(def, args)
	}
	if hasInstantiating {
		m.printDefPath(middle.CrateRoot(instantiating), ty.GenericArgs{})
	}
	return m.finish()
}

// MangleCgu returns the v0 name of codegen unit index of crate krate
// (rustc mangle_cgu with a CGU index).
func MangleCgu(tcx *middle.Ctxt, krate base.CrateNum, index uint64) string {
	m := newMangler(tcx, "_R", false)
	m.out = append(m.out, 'N', 'S')
	m.printDefPath(middle.CrateRoot(krate), ty.GenericArgs{})
	m.pushDisambiguator(index)
	m.pushIdent("cgu")
	return m.finish()
}

// MangleCguNamed returns the v0 name of the codegen unit named name of
// crate krate, encoded as a str-typed generic argument of the cgu shim path
// (rustc mangle_cgu with a CGU name).
func MangleCguNamed(tcx *middle.Ctxt, krate base.CrateNum, name string) string {
	m := newMangler(tcx, "_R", false)
	m.out = append(m.out, 'I', 'N', 'S')
	m.printDefPath(middle.CrateRoot(krate), ty.GenericArgs{})
	m.pushDisambiguator(0)
	m.pushIdent("cgu")
	m.out = append(m.out, "KRe"...)
	m.out = appendHexBytes(m.out, name)
	m.out = append(m.out, '_', 'E')
	return m.finish()
}

// TypeIdForTraitRef returns the v0 path of trait without prefix or
// backreference base (rustc typeid_for_trait_ref, used for vtable
// visibility metadata).
func TypeIdForTraitRef(tcx *middle.Ctxt, trait base.DefId) string {
	m := newMangler(tcx, "", false)
	m.printDefPath(trait, ty.GenericArgs{})
	return m.finish()
}

// ---------------------------------------------------------------- encoding helpers

const base62Digits = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"

// appendBase62 appends x in base 62.
func appendBase62(b []byte, x uint64) []byte {
	var buf [11]byte
	i := len(buf)
	for {
		i--
		buf[i] = base62Digits[x%62]
		x /= 62
		if x == 0 {
			break
		}
	}
	return append(b, buf[i:]...)
}

// appendBase62Fixed appends x in base 62 padded with zeros to 11 digits,
// the length of the largest u64 (rustc to_base_fixed_len(62)).
func appendBase62Fixed(b []byte, x uint64) []byte {
	var buf [11]byte
	for i := len(buf) - 1; i >= 0; i-- {
		buf[i] = base62Digits[x%62]
		x /= 62
	}
	return append(b, buf[:]...)
}

// appendInteger62 appends a `_`-terminated base-62 integer: 0 is `_`, x > 0
// is x-1 in base 62 followed by `_` (rustc push_integer_62).
func appendInteger62(b []byte, x uint64) []byte {
	if x > 0 {
		b = appendBase62(b, x-1)
	}
	return append(b, '_')
}

// appendHexBytes appends the bytes of s as two lowercase hex digits each.
func appendHexBytes(b []byte, s string) []byte {
	const hexDigits = "0123456789abcdef"
	for i := range len(s) {
		b = append(b, hexDigits[s[i]>>4], hexDigits[s[i]&0xf])
	}
	return b
}

// appendHex128 appends v in lowercase hex without leading zeros.
func appendHex128(b []byte, v base.Uint128) []byte {
	if v.Hi == 0 {
		return strconv.AppendUint(b, v.Lo, 16)
	}
	b = strconv.AppendUint(b, v.Hi, 16)
	lo := strconv.FormatUint(v.Lo, 16)
	for i := len(lo); i < 16; i++ {
		b = append(b, '0')
	}
	return append(b, lo...)
}

// appendIdent appends an identifier: its length, a `_` separator when it
// starts with a digit or `_`, then the identifier, punycode-encoded with a
// `u` prefix if it is not ASCII (rustc push_ident).
func appendIdent(b []byte, ident string) []byte {
	ascii := true
	for i := range len(ident) {
		c := ident[i]
		switch {
		case c == '_' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9':
		case c >= 0x80:
			ascii = false
		default:
			base.Bugf("mangle: bad byte %d in identifier %q", c, ident)
		}
	}
	if !ascii {
		b = append(b, 'u')
		ident = punycodeEncode(ident)
	}
	b = strconv.AppendInt(b, int64(len(ident)), 10)
	if len(ident) > 0 && (ident[0] == '_' || '0' <= ident[0] && ident[0] <= '9') {
		b = append(b, '_')
	}
	return append(b, ident...)
}

func (m *v0Mangler) pushIdent(s string) { m.out = appendIdent(m.out, s) }

func (m *v0Mangler) pushInteger62(x uint64) { m.out = appendInteger62(m.out, x) }

// pushOptInteger62 appends nothing for 0 and tag followed by
// integer62(x-1) otherwise (rustc push_opt_integer_62).
func (m *v0Mangler) pushOptInteger62(tag byte, x uint64) {
	if x > 0 {
		m.out = append(m.out, tag)
		m.pushInteger62(x - 1)
	}
}

func (m *v0Mangler) pushDisambiguator(d uint64) { m.pushOptInteger62('s', d) }

// pushDisambiguatorFixedLen appends a hash disambiguator with a fixed-length
// base-62 encoding (rustc push_disambiguator_fixed_len).
func (m *v0Mangler) pushDisambiguatorFixedLen(h uint64) {
	m.out = appendDisambiguatorFixedLen(m.out, h)
}

func appendDisambiguatorFixedLen(b []byte, h uint64) []byte {
	if h == 0 {
		return b
	}
	b = append(b, 's')
	if h > 1 {
		b = appendBase62Fixed(b, h-2)
	}
	return append(b, '_')
}

func (m *v0Mangler) printBackref(i int) {
	m.out = append(m.out, 'B')
	m.pushInteger62(uint64(i - m.startOffset))
}

// ---------------------------------------------------------------- paths

// printDefPath prints the path of def with args, or a backreference to an
// earlier occurrence (rustc V0SymbolMangler::print_def_path).
func (m *v0Mangler) printDefPath(def base.DefId, args ty.GenericArgs) {
	key := pathKey{def, args}
	if i, ok := m.paths.get(key); ok {
		m.printBackref(i)
		return
	}
	start := len(m.out)
	m.defaultPrintDefPath(def, args)
	m.paths.put(key, start)
}

// defaultPrintDefPath is rustc's Printer::default_print_def_path.
func (m *v0Mangler) defaultPrintDefPath(def base.DefId, args ty.GenericArgs) {
	tcx := m.tcx
	key := tcx.DefKey(def)
	switch key.Data.Data.Kind {
	case ty.DPCrateRoot:
		m.printCrateName(def.Krate)
		return
	case ty.DPImpl:
		m.printImplPath(def, args)
		return
	}
	parent := base.DefId{Krate: def.Krate, Index: key.Parent}
	parentArgs := args
	traitQualifyParent := false
	if !args.IsEmpty() {
		generics := tcx.GenericsOf(def)
		if n := min(generics.ParentCount, args.Len()); n == 0 {
			parentArgs = ty.GenericArgs{}
		} else {
			parentArgs = args.Prefix(n)
		}
		switch key.Data.Data.Kind {
		case ty.DPClosure:
			// The coroutine of a coroutine-closure also prints its kind.
			ck := tcx.CoroutineKind(def)
			if ck.Tag == ty.DesugaredCoroutine && ck.Source == ty.SourceClosure && args.Len() > parentArgs.Len() {
				m.printCoroutineWithKind(def, parentArgs, args.At(parentArgs.Len()).ExpectTy())
				return
			}
			// Closures' own generics are only captures: not printed.
		case ty.DPSyntheticCoroutineBody, ty.DPAnonConst:
			// No distinct generics to print.
		default:
			if !generics.IsOwnEmpty() && args.Len() >= generics.Count() {
				own := generics.OwnArgsNoDefaults(tcx, args)
				m.printPathWithGenericArgs(own, func() { m.printDefPath(def, parentArgs) })
				return
			}
		}
		traitQualifyParent = generics.HasSelf && generics.Parent == parent &&
			parentArgs.Len() == generics.ParentCount && tcx.GenericsOf(parent).ParentCount == 0
	}
	m.printPathWithSimple(key.Data, func() {
		if traitQualifyParent {
			m.printPathWithQualified(parentArgs.TypeAt(0), ty.TraitRef{Def: parent, Args: parentArgs})
		} else {
			m.printDefPath(parent, parentArgs)
		}
	})
}

// printCoroutineWithKind prints the coroutine def with its parent args and
// its kind type as generic args (rustc print_coroutine_with_kind).
func (m *v0Mangler) printCoroutineWithKind(def base.DefId, parentArgs ty.GenericArgs, kind *ty.Ty) {
	m.printPathWithGenericArgs([]ty.GenericArg{ty.TypeArg(kind)}, func() { m.printDefPath(def, parentArgs) })
}

// printImplPath is rustc's V0SymbolMangler::print_impl_path.
func (m *v0Mangler) printImplPath(impl base.DefId, args ty.GenericArgs) {
	tcx := m.tcx
	key := tcx.DefKey(impl)
	parent := base.DefId{Krate: impl.Krate, Index: key.Parent}

	selfTy := tcx.TypeOf(impl)
	traitRef, isTrait := tcx.ImplTraitRef(impl)
	generics := tcx.GenericsOf(impl)
	// A nested item of an impl item has no args for the impl, and coverage
	// mangles items with identity args: both print the identity-instantiated
	// header, normalized in the impl's own param env. Partially instantiated
	// polymorphic headers are never mangled.
	identity := generics.Count() > args.Len() || isIdentityArgs(tcx, generics, args.Slice())
	if !identity {
		if args.HasParam() {
			base.Bugf("mangle: mangling partially instantiated polymorphic impl %s with %v", tcx.DefPathDebugStr(impl), args)
		}
		selfTy = ty.Instantiate(selfTy, args)
		if isTrait {
			traitRef = ty.Instantiate(traitRef, args)
		}
	}
	env := func() ty.TypingEnv {
		if identity {
			return tcx.TypingEnvPostAnalysis(impl)
		}
		return ty.FullyMonomorphized
	}
	if isTrait {
		if traitRef.Flags()&ty.HasAlias != 0 {
			traitRef = middle.NormalizeErasingRegionsOf(tcx, env(), traitRef)
		}
		selfTy = traitRef.SelfTy()
	} else if selfTy.Flags()&ty.HasAlias != 0 {
		selfTy = middle.NormalizeErasingRegionsOf(tcx, env(), selfTy)
	}

	if isTrait {
		m.out = append(m.out, 'X')
	} else {
		m.out = append(m.out, 'M')
	}
	if isTrait && args.HasParam() {
		// Encode the impl's generic args when they are parameters.
		m.printPathWithGenericArgs(args.Slice(), func() {
			m.out = append(m.out, 'N', 'I')
			m.printDefPath(parent, ty.GenericArgs{})
			m.pushDisambiguator(uint64(key.Data.Disambiguator))
			m.pushIdent("")
		})
	} else {
		// rustc adds the number of `#[export_stable]` impls of the crate;
		// gorustc has none.
		m.pushDisambiguator(uint64(key.Data.Disambiguator))
		m.printDefPath(parent, ty.GenericArgs{})
	}
	m.printType(selfTy)
	if isTrait {
		m.printDefPath(traitRef.Def, traitRef.Args)
	}
}

// isIdentityArgs reports whether the first generics.Count() args are the
// identity args of generics' item: each parameter itself (rustc compares
// with the interned identity_for_item list; parameters are interned by
// index and name).
func isIdentityArgs(tcx *middle.Ctxt, generics *ty.Generics, args []ty.GenericArg) bool {
	for i := range generics.Count() {
		p := generics.ParamAt(tcx, i)
		if p.Kind == ty.TypeParamKind {
			t := args[i].Ty()
			if t == nil || t.Kind() != ty.Param || t.ParamTy() != (ty.ParamTy{Index: p.Index, Name: p.Name}) {
				return false
			}
		} else {
			c := args[i].Const()
			if c == nil || c.Kind() != ty.ConstParam || c.ParamConst() != (ty.ParamConst{Index: p.Index, Name: p.Name}) {
				return false
			}
		}
	}
	return true
}

// printCrateName prints `C`, the crate's disambiguator unless exportable,
// and its name (rustc print_crate_name).
func (m *v0Mangler) printCrateName(c base.CrateNum) {
	m.out = append(m.out, 'C')
	cr := m.tcx.Crate(c)
	if !m.exportable {
		m.pushDisambiguatorFixedLen(cr.StableID)
	}
	m.pushIdent(cr.Name)
}

// printPathWithQualified prints `<self_ty as Trait>` (rustc
// print_path_with_qualified).
func (m *v0Mangler) printPathWithQualified(selfTy *ty.Ty, traitRef ty.TraitRef) {
	m.out = append(m.out, 'Y')
	m.printType(selfTy)
	m.printDefPath(traitRef.Def, traitRef.Args)
}

// printPathWithSimple appends the path component data to the prefix
// printed by printPrefix (rustc print_path_with_simple).
func (m *v0Mangler) printPathWithSimple(data ty.DisambiguatedDefPathData, printPrefix func()) {
	var ns byte
	switch data.Data.Kind {
	case ty.DPForeignMod:
		// Items of extern blocks live in the enclosing module.
		printPrefix()
		return
	case ty.DPTypeNs:
		ns = 't'
	case ty.DPValueNs:
		ns = 'v'
	case ty.DPClosure:
		ns = 'C'
	case ty.DPCtor:
		ns = 'c'
	case ty.DPAnonConst:
		ns = 'K'
	case ty.DPOpaqueTy:
		ns = 'i'
	case ty.DPSyntheticCoroutineBody:
		ns = 's'
	case ty.DPNestedStatic:
		ns = 'n'
	case ty.DPGlobalAsm:
		ns = 'a'
	default:
		base.Bugf("mangle: unexpected DefPathData %v", data.Data.Kind)
	}
	name, _ := data.Data.OptName()
	m.out = append(m.out, 'N', ns)
	printPrefix()
	m.pushDisambiguator(uint64(data.Disambiguator))
	m.pushIdent(name)
}

// printPathWithGenericArgs prints `I<prefix><args>E`, or only the prefix
// when there are no args (rustc print_path_with_generic_args).
func (m *v0Mangler) printPathWithGenericArgs(args []ty.GenericArg, printPrefix func()) {
	if len(args) == 0 {
		printPrefix()
		return
	}
	m.out = append(m.out, 'I')
	printPrefix()
	for _, a := range args {
		if t := a.Ty(); t != nil {
			m.printType(t)
		} else {
			m.out = append(m.out, 'K')
			m.printConst(a.ExpectConst())
		}
	}
	m.out = append(m.out, 'E')
}

// ---------------------------------------------------------------- types

// basicTypes are the single-character encodings, never backreferenced.
var (
	intCodes   = [...]string{ty.Isize: "i", ty.I8: "a", ty.I16: "s", ty.I32: "l", ty.I64: "x", ty.I128: "n"}
	uintCodes  = [...]string{ty.Usize: "j", ty.U8: "h", ty.U16: "t", ty.U32: "m", ty.U64: "y", ty.U128: "o"}
	floatCodes = [...]string{ty.F16: "C3f16", ty.F32: "f", ty.F64: "d", ty.F128: "C4f128"}
)

// printType is rustc's V0SymbolMangler::print_type.
func (m *v0Mangler) printType(t *ty.Ty) {
	switch t.Kind() {
	case ty.Bool:
		m.out = append(m.out, 'b')
		return
	case ty.Char:
		m.out = append(m.out, 'c')
		return
	case ty.Str:
		m.out = append(m.out, 'e')
		return
	case ty.Int:
		m.out = append(m.out, intCodes[t.IntTy()]...)
		return
	case ty.Uint:
		m.out = append(m.out, uintCodes[t.UintTy()]...)
		return
	case ty.Float:
		m.out = append(m.out, floatCodes[t.FloatTy()]...)
		return
	case ty.Never:
		m.out = append(m.out, 'z')
		return
	case ty.Tuple:
		if t.TupleFields().Len() == 0 {
			m.out = append(m.out, 'u')
			return
		}
	case ty.Param:
		// Only in the identity-instantiated header of an impl whose
		// nested item is being mangled.
		m.out = append(m.out, 'p')
		return
	}

	if i, ok := m.types.get(t); ok {
		m.printBackref(i)
		return
	}
	start := len(m.out)

	switch t.Kind() {
	case ty.Ref:
		if t.Mutbl() == ty.Mut {
			m.out = append(m.out, 'Q')
		} else {
			m.out = append(m.out, 'R')
		}
		m.printType(t.Elem())
	case ty.RawPtr:
		if t.Mutbl() == ty.Mut {
			m.out = append(m.out, 'O')
		} else {
			m.out = append(m.out, 'P')
		}
		m.printType(t.Elem())
	case ty.Pat:
		m.out = append(m.out, 'W')
		m.printType(t.Elem())
		m.printPat(t.Pattern())
	case ty.Array:
		m.out = append(m.out, 'A')
		m.printType(t.Elem())
		m.printConst(t.ArrayLen())
	case ty.Slice:
		m.out = append(m.out, 'S')
		m.printType(t.Elem())
	case ty.Tuple:
		m.out = append(m.out, 'T')
		for _, f := range t.TupleFields().Slice() {
			m.printType(f)
		}
		m.out = append(m.out, 'E')
	case ty.Adt:
		m.printDefPath(t.AdtDef().Did, t.Args())
	case ty.Closure, ty.CoroutineClosure, ty.Coroutine, ty.FnDef:
		m.printDefPath(t.DefId(), t.Args())
	case ty.Alias:
		// Projections remain in identity-instantiated impl headers.
		if t.AliasKind() != ty.Projection {
			base.Bugf("mangle: unexpected alias type %v", t)
		}
		m.printDefPath(t.DefId(), t.Args())
	case ty.Foreign:
		m.printDefPath(t.DefId(), ty.GenericArgs{})
	case ty.FnPtr:
		m.printFnSig(t.FnSig())
	case ty.Dynamic:
		m.out = append(m.out, 'D')
		m.printDynExistential(t.Preds())
		// The trait object's region, always erased: `L_`.
		m.out = append(m.out, 'L', '_')
	default:
		base.Bugf("mangle: unexpected type %v (%v)", t, t.Kind())
	}

	m.types.put(t, start)
}

// printFnSig prints a fn pointer type: `F`, `U` if unsafe, the ABI, the
// inputs (`w` before a splatted one), `v` if C-variadic, `E`, the output.
func (m *v0Mangler) printFnSig(sig *ty.FnSig) {
	m.out = append(m.out, 'F')
	if sig.Safety() == ty.Unsafe {
		m.out = append(m.out, 'U')
	}
	switch abi := sig.Abi(); abi {
	case ty.AbiRust:
	case ty.AbiC:
		m.out = append(m.out, 'K', 'C')
	default:
		m.out = append(m.out, 'K')
		name := []byte(abi.Name())
		for i, c := range name {
			if c == '-' {
				name[i] = '_'
			}
		}
		m.pushIdent(string(name))
	}
	splat, hasSplat := sig.Splatted()
	for i, in := range sig.Inputs() {
		if hasSplat && splat == i {
			m.out = append(m.out, 'w')
		}
		m.printType(in)
	}
	if sig.CVariadic() {
		m.out = append(m.out, 'v')
	}
	m.out = append(m.out, 'E')
	m.printType(sig.Output())
}

// printDynExistential prints the bounds of a trait object in canonical
// order, then `E` (rustc print_dyn_existential; without late-bound regions
// there is no `G` binder).
func (m *v0Mangler) printDynExistential(preds ty.ExistentialPredicates) {
	for _, p := range preds.Slice() {
		switch p.Kind {
		case ty.ExTrait:
			// The dummy self type cannot appear in parameter defaults,
			// so default elision is unaffected by it.
			tr := p.TraitRef().WithSelfTy(ty.Types.TraitObjectDummySelf)
			m.printDefPath(tr.Def, tr.Args)
		case ty.ExProjection:
			m.out = append(m.out, 'p')
			m.pushIdent(m.tcx.ItemName(p.Def))
			if t := p.Term.Ty(); t != nil {
				m.printType(t)
			} else {
				m.out = append(m.out, 'K')
				m.printConst(p.Term.Const())
			}
		case ty.ExAutoTrait:
			m.printDefPath(p.Def, ty.GenericArgs{})
		}
	}
	m.out = append(m.out, 'E')
}

// printPat prints the pattern of a pattern type (rustc print_pat).
func (m *v0Mangler) printPat(p *ty.Pattern) {
	switch p.Kind() {
	case ty.PatRange:
		start, end := p.Range()
		m.out = append(m.out, 'R')
		m.printConst(start)
		m.printConst(end)
	case ty.PatNotNull:
		m.printType(ty.Types.Unit)
	case ty.PatOr:
		m.out = append(m.out, 'O')
		for _, q := range p.Or() {
			m.printPat(q)
		}
		m.out = append(m.out, 'E')
	}
}

// ---------------------------------------------------------------- consts

// printConst is rustc's V0SymbolMangler::print_const.
func (m *v0Mangler) printConst(c *ty.Const) {
	switch c.Kind() {
	case ty.ConstValue:
	case ty.ConstParam:
		// Only in identity-instantiated impl headers; never cached.
		m.out = append(m.out, 'p')
		return
	case ty.ConstUnevaluated:
		uv := c.Unevaluated()
		m.printDefPath(uv.Def, uv.Args)
		return
	default:
		base.Bugf("mangle: unexpected const %v", c)
	}

	if i, ok := m.consts.get(c); ok {
		m.printBackref(i)
		return
	}
	start := len(m.out)
	ct := c.Ty()
	val := c.ValTree()

	switch ct.Kind() {
	case ty.Uint, ty.Int, ty.Bool, ty.Char:
		m.printType(ct)
		s := val.Leaf()
		bits := s.Data()
		if ct.Kind() == ty.Int {
			v := s.Signed()
			if v.Hi>>63 != 0 {
				m.out = append(m.out, 'n')
				v = v.Neg()
			}
			bits = v
		}
		m.out = appendHex128(m.out, bits)
		m.out = append(m.out, '_')
	case ty.Str:
		m.out = append(m.out, 'e')
		for _, b := range val.Branch() {
			s := b.ValTree().Leaf()
			if s.Size() != 1 {
				base.Bugf("mangle: str constant with non-byte element %v", b)
			}
			x := byte(s.Data().Lo)
			const hexDigits = "0123456789abcdef"
			m.out = append(m.out, hexDigits[x>>4], hexDigits[x&0xf])
		}
		m.out = append(m.out, '_')
	case ty.Ref:
		if ct.Mutbl() == ty.Mut {
			m.out = append(m.out, 'Q')
		} else {
			m.out = append(m.out, 'R')
		}
		m.printConst(ty.NewValueConst(ct.Elem(), val))
	case ty.Array, ty.Slice:
		m.out = append(m.out, 'A')
		m.printConstFields(val.Branch())
	case ty.Tuple:
		m.out = append(m.out, 'T')
		m.printConstFields(val.Branch())
	case ty.Adt:
		m.printAdtConst(ct, val)
	default:
		base.Bugf("mangle: unsupported constant of type %v (%v)", ct, c)
	}

	m.consts.put(c, start)
}

func (m *v0Mangler) printConstFields(fields []*ty.Const) {
	for _, f := range fields {
		m.printConst(f)
	}
	m.out = append(m.out, 'E')
}

// printAdtConst prints a struct or enum value: `V`, the variant's path,
// then `U` (unit), `T<fields>E` (tuple) or `S<name field>...E` (struct).
func (m *v0Mangler) printAdtConst(ct *ty.Ty, val ty.ValTree) {
	adt := ct.AdtDef()
	fields := val.Branch()
	variantIdx := 0
	switch {
	case adt.IsEnum():
		if len(fields) == 0 {
			base.Bugf("mangle: enum constant without variant index")
		}
		variantIdx = int(fields[0].ValTree().Leaf().Data().Lo)
		fields = fields[1:]
	case adt.IsUnion():
		base.Bugf("mangle: union constant %v", ct)
	}
	variant := &adt.Variants[variantIdx]

	m.out = append(m.out, 'V')
	m.printDefPath(variant.Def, ct.Args())
	switch {
	case variant.HasCtor && variant.CtorKind == base.CtorConst:
		m.out = append(m.out, 'U')
	case variant.HasCtor:
		m.out = append(m.out, 'T')
		m.printConstFields(fields)
	default:
		m.out = append(m.out, 'S')
		for i := range variant.Fields {
			// The field's def key gives its name and disambiguator.
			data := m.tcx.DefKey(variant.Fields[i].Did).Data
			name, _ := data.Data.OptName()
			m.pushDisambiguator(uint64(data.Disambiguator))
			m.pushIdent(name)
			m.printConst(fields[i])
		}
		m.out = append(m.out, 'E')
	}
}
