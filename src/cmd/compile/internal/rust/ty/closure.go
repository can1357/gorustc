package ty

import (
	"cmd/compile/internal/rust/base"
)

// ClosureKind is the Fn trait a closure implements at most.
type ClosureKind uint8

const (
	ClosureFn ClosureKind = iota
	ClosureFnMut
	ClosureFnOnce
)

func (k ClosureKind) String() string { return [...]string{"Fn", "FnMut", "FnOnce"}[k] }

// Extends reports whether a closure of kind k implements the trait of kind
// other (Fn extends FnMut extends FnOnce).
func (k ClosureKind) Extends(other ClosureKind) bool { return k <= other }

// ToOptClosureKind decodes a closure kind type (see [FromClosureKind]).
// It returns false for parameters and inference variables; an error type
// decodes as Fn.
func (t *Ty) ToOptClosureKind() (ClosureKind, bool) {
	switch t.kind {
	case Int:
		switch t.IntTy() {
		case I8:
			return ClosureFn, true
		case I16:
			return ClosureFnMut, true
		case I32:
			return ClosureFnOnce, true
		}
	case Param, Infer:
		return 0, false
	case Error:
		return ClosureFn, true
	}
	base.Bugf("ty: cannot convert %v to a closure kind", t)
	return 0, false
}

// ClosureArgs views the arguments of a closure type. Layout (rustc
// ClosureArgs): the typeck root's arguments, then the closure kind type
// (see [FromClosureKind]), the signature as a fn pointer type, and the
// tupled upvar types.
type ClosureArgs struct{ Args GenericArgs }

// NewClosureArgs builds closure arguments.
func NewClosureArgs(parent GenericArgs, kindTy, sigAsFnPtrTy, tupledUpvarsTy *Ty) ClosureArgs {
	return ClosureArgs{parent.Append(TypeArg(kindTy), TypeArg(sigAsFnPtrTy), TypeArg(tupledUpvarsTy))}
}

func (c ClosureArgs) split(n int) []GenericArg {
	s := c.Args.Slice()
	if len(s) < n {
		base.Bugf("ty: closure args %v have fewer than %d synthetic arguments", c.Args, n)
	}
	return s[len(s)-n:]
}

// ParentArgs returns the typeck root's arguments.
func (c ClosureArgs) ParentArgs() GenericArgs { return c.Args.Prefix(c.Args.Len() - 3) }

// KindTy returns the closure kind type.
func (c ClosureArgs) KindTy() *Ty { return c.split(3)[0].ExpectTy() }

// SigAsFnPtrTy returns the signature as a fn pointer type.
func (c ClosureArgs) SigAsFnPtrTy() *Ty { return c.split(3)[1].ExpectTy() }

// TupledUpvarsTy returns the tuple of upvar types (an inference variable
// until upvar analysis).
func (c ClosureArgs) TupledUpvarsTy() *Ty { return c.split(3)[2].ExpectTy() }

// UpvarTys returns the upvar types; empty if the tuple is not known yet or
// is an error.
func (c ClosureArgs) UpvarTys() []*Ty { return upvarTys(c.TupledUpvarsTy()) }

// Kind returns the closure kind; the kind type must be known.
func (c ClosureArgs) Kind() ClosureKind {
	k, ok := c.KindTy().ToOptClosureKind()
	if !ok {
		base.Bugf("ty: closure kind not known in %v", c.Args)
	}
	return k
}

// Sig returns the closure signature.
func (c ClosureArgs) Sig() *FnSig {
	t := c.SigAsFnPtrTy()
	if t.kind != FnPtr {
		base.Bugf("ty: closure_sig_as_fn_ptr_ty is not a fn pointer: %v", t)
	}
	return t.FnSig()
}

func upvarTys(t *Ty) []*Ty {
	switch t.kind {
	case Tuple:
		return t.TupleFields().Slice()
	case Error, Infer:
		return nil
	}
	base.Bugf("ty: upvar tuple is %v", t)
	return nil
}

// CoroutineArgs views the arguments of a coroutine type. Layout (rustc
// CoroutineArgs): the typeck root's arguments, then the kind type (unit for
// plain coroutines; the closure kind encoding for coroutines returned by
// coroutine-closures), resume, yield and return types, and the tupled
// upvar types.
type CoroutineArgs struct{ Args GenericArgs }

// NewCoroutineArgs builds coroutine arguments.
func NewCoroutineArgs(parent GenericArgs, kindTy, resumeTy, yieldTy, returnTy, tupledUpvarsTy *Ty) CoroutineArgs {
	return CoroutineArgs{parent.Append(TypeArg(kindTy), TypeArg(resumeTy), TypeArg(yieldTy),
		TypeArg(returnTy), TypeArg(tupledUpvarsTy))}
}

func (c CoroutineArgs) split() []GenericArg {
	s := c.Args.Slice()
	if len(s) < 5 {
		base.Bugf("ty: coroutine args %v have fewer than 5 synthetic arguments", c.Args)
	}
	return s[len(s)-5:]
}

// ParentArgs returns the typeck root's arguments.
func (c CoroutineArgs) ParentArgs() GenericArgs { return c.Args.Prefix(c.Args.Len() - 5) }

// KindTy returns the kind type.
func (c CoroutineArgs) KindTy() *Ty { return c.split()[0].ExpectTy() }

// ResumeTy returns the resume type.
func (c CoroutineArgs) ResumeTy() *Ty { return c.split()[1].ExpectTy() }

// YieldTy returns the yield type.
func (c CoroutineArgs) YieldTy() *Ty { return c.split()[2].ExpectTy() }

// ReturnTy returns the return type.
func (c CoroutineArgs) ReturnTy() *Ty { return c.split()[3].ExpectTy() }

// TupledUpvarsTy returns the tuple of upvar types.
func (c CoroutineArgs) TupledUpvarsTy() *Ty { return c.split()[4].ExpectTy() }

// UpvarTys returns the upvar types; empty if not known yet.
func (c CoroutineArgs) UpvarTys() []*Ty { return upvarTys(c.TupledUpvarsTy()) }

// GenSig is the resume, yield and return types of a coroutine.
type GenSig struct {
	ResumeTy, YieldTy, ReturnTy *Ty
}

// Sig returns the coroutine signature.
func (c CoroutineArgs) Sig() GenSig {
	s := c.split()
	return GenSig{s[1].ExpectTy(), s[2].ExpectTy(), s[3].ExpectTy()}
}

// CoroutineClosureArgs views the arguments of a coroutine-closure (async
// closure) type. Layout (rustc CoroutineClosureArgs): the typeck root's
// arguments, then the closure kind type, the signature parts type (a fn
// pointer `fn(resume_ty, tupled_inputs) -> (yield_ty, return_ty)`, resume type
// first as in rustc's CoroutineClosureArgs::coroutine_closure_sig), the
// tupled upvar types, and the coroutine-captures-by-ref type (a fn pointer
// `fn() -> (by-ref captures...)`).
type CoroutineClosureArgs struct{ Args GenericArgs }

// NewCoroutineClosureArgs builds coroutine-closure arguments.
func NewCoroutineClosureArgs(parent GenericArgs, kindTy, signaturePartsTy, tupledUpvarsTy, capturesByRefTy *Ty) CoroutineClosureArgs {
	return CoroutineClosureArgs{parent.Append(TypeArg(kindTy), TypeArg(signaturePartsTy),
		TypeArg(tupledUpvarsTy), TypeArg(capturesByRefTy))}
}

func (c CoroutineClosureArgs) split() []GenericArg {
	s := c.Args.Slice()
	if len(s) < 4 {
		base.Bugf("ty: coroutine-closure args %v have fewer than 4 synthetic arguments", c.Args)
	}
	return s[len(s)-4:]
}

// ParentArgs returns the typeck root's arguments.
func (c CoroutineClosureArgs) ParentArgs() GenericArgs { return c.Args.Prefix(c.Args.Len() - 4) }

// KindTy returns the closure kind type.
func (c CoroutineClosureArgs) KindTy() *Ty { return c.split()[0].ExpectTy() }

// Kind returns the closure kind; the kind type must be known.
func (c CoroutineClosureArgs) Kind() ClosureKind {
	k, ok := c.KindTy().ToOptClosureKind()
	if !ok {
		base.Bugf("ty: coroutine-closure kind not known in %v", c.Args)
	}
	return k
}

// SignaturePartsTy returns the signature parts fn pointer type.
func (c CoroutineClosureArgs) SignaturePartsTy() *Ty { return c.split()[1].ExpectTy() }

// TupledUpvarsTy returns the tuple of (by-move) upvar types.
func (c CoroutineClosureArgs) TupledUpvarsTy() *Ty { return c.split()[2].ExpectTy() }

// UpvarTys returns the upvar types; empty if not known yet.
func (c CoroutineClosureArgs) UpvarTys() []*Ty { return upvarTys(c.TupledUpvarsTy()) }

// CoroutineCapturesByRefTy returns the by-ref captures fn pointer type.
func (c CoroutineClosureArgs) CoroutineCapturesByRefTy() *Ty { return c.split()[3].ExpectTy() }

// CoroutineClosureSignature is the decoded signature of a coroutine-closure.
type CoroutineClosureSignature struct {
	TupledInputsTy, ResumeTy, YieldTy, ReturnTy *Ty
	// Sig is the signature parts fn pointer's signature (always safe,
	// rust-call or Rust ABI, not C-variadic).
	Sig *FnSig
}

// CoroutineClosureSig decodes the signature parts type.
func (c CoroutineClosureArgs) CoroutineClosureSig() CoroutineClosureSignature {
	t := c.SignaturePartsTy()
	if t.kind != FnPtr {
		base.Bugf("ty: signature_parts_ty is not a fn pointer: %v", t)
	}
	sig := t.FnSig()
	in := sig.Inputs()
	if len(in) != 2 {
		base.Bugf("ty: signature_parts_ty has %d inputs", len(in))
	}
	out := sig.Output()
	if out.kind != Tuple || out.TupleFields().Len() != 2 {
		base.Bugf("ty: signature_parts_ty output is %v", out)
	}
	f := out.TupleFields()
	return CoroutineClosureSignature{ResumeTy: in[0], TupledInputsTy: in[1], YieldTy: f.At(0), ReturnTy: f.At(1), Sig: sig}
}

// ToCoroutine builds the coroutine type returned by a coroutine-closure
// given the coroutine kind type and its upvars (rustc
// CoroutineClosureSignature::to_coroutine).
func (s CoroutineClosureSignature) ToCoroutine(parent GenericArgs, coroutineKindTy *Ty, coroutineDef base.DefId, tupledUpvarsTy *Ty) *Ty {
	args := NewCoroutineArgs(parent, coroutineKindTy, s.ResumeTy, s.YieldTy, s.ReturnTy, tupledUpvarsTy)
	return NewCoroutine(coroutineDef, args.Args)
}

// ToCoroutineGivenKindAndUpvars builds the coroutine returned for goalKind
// (rustc to_coroutine_given_kind_and_upvars, regions erased).
func (s CoroutineClosureSignature) ToCoroutineGivenKindAndUpvars(parent GenericArgs, coroutineDef base.DefId, goalKind ClosureKind, closureTupledUpvarsTy, capturesByRefTy *Ty) *Ty {
	up := TupledUpvarsByClosureKind(goalKind, s.TupledInputsTy, closureTupledUpvarsTy, capturesByRefTy)
	return s.ToCoroutine(parent, FromCoroutineClosureKind(goalKind), coroutineDef, up)
}

// TupledUpvarsByClosureKind computes the upvars of the coroutine a
// coroutine-closure returns for kind: the inputs followed by the by-ref
// captures for Fn/FnMut, or by the by-move upvars for FnOnce (rustc
// tupled_upvars_by_closure_kind with the env region erased).
func TupledUpvarsByClosureKind(kind ClosureKind, tupledInputsTy, closureTupledUpvarsTy, capturesByRefTy *Ty) *Ty {
	if tupledInputsTy.kind == Error {
		return tupledInputsTy
	}
	if capturesByRefTy.kind == Error {
		return capturesByRefTy
	}
	in := tupledInputsTy.TupleFields().Slice()
	var rest []*Ty
	if kind == ClosureFnOnce {
		rest = closureTupledUpvarsTy.TupleFields().Slice()
	} else {
		if capturesByRefTy.kind != FnPtr {
			base.Bugf("ty: coroutine_captures_by_ref_ty is not a fn pointer: %v", capturesByRefTy)
		}
		rest = capturesByRefTy.FnSig().Output().TupleFields().Slice()
	}
	all := make([]*Ty, 0, len(in)+len(rest))
	return NewTup(append(append(all, in...), rest...)...)
}

// InlineConstArgs views the arguments of an inline const: the typeck root's
// arguments followed by the const's type.
type InlineConstArgs struct{ Args GenericArgs }

// ParentArgs returns the typeck root's arguments.
func (c InlineConstArgs) ParentArgs() GenericArgs { return c.Args.Prefix(c.Args.Len() - 1) }

// Ty returns the type of the inline const.
func (c InlineConstArgs) Ty() *Ty { return c.Args.TypeAt(c.Args.Len() - 1) }

// Movability says whether a coroutine may be moved after being resumed.
type Movability uint8

const (
	Static Movability = iota
	Movable
)

// CoroutineDesugaring is the source construct of a desugared coroutine.
type CoroutineDesugaring uint8

const (
	DesugarAsync CoroutineDesugaring = iota
	DesugarGen
	DesugarAsyncGen
)

// CoroutineSource is where a desugared coroutine comes from.
type CoroutineSource uint8

const (
	SourceBlock CoroutineSource = iota
	SourceClosure
	SourceFn
)

// CoroutineKindTag distinguishes the variants of [CoroutineKind].
type CoroutineKindTag uint8

const (
	// NotCoroutine: the def is not a coroutine (rustc None).
	NotCoroutine CoroutineKindTag = iota
	// DesugaredCoroutine: async/gen/async gen block, fn or closure body.
	DesugaredCoroutine
	// PlainCoroutine: `#[coroutine] || { yield }`.
	PlainCoroutine
)

// CoroutineKind is rustc_hir::CoroutineKind; the zero value means "not a
// coroutine" (rustc's Option::None from the coroutine_kind query).
type CoroutineKind struct {
	Tag        CoroutineKindTag
	Desugaring CoroutineDesugaring
	Source     CoroutineSource
	Movability Movability // PlainCoroutine only
}

// IsCoroutine reports whether k describes a coroutine.
func (k CoroutineKind) IsCoroutine() bool { return k.Tag != NotCoroutine }

// GetMovability returns the movability (async and async gen are static,
// gen is movable).
func (k CoroutineKind) GetMovability() Movability {
	switch k.Tag {
	case DesugaredCoroutine:
		if k.Desugaring == DesugarGen {
			return Movable
		}
		return Static
	case PlainCoroutine:
		return k.Movability
	}
	base.Bugf("ty: movability of a non-coroutine")
	return 0
}

// IsFnLike reports whether k is the body of an async/gen fn.
func (k CoroutineKind) IsFnLike() bool { return k.Tag == DesugaredCoroutine && k.Source == SourceFn }

// IsAsyncDesugaring reports whether k is async or async gen.
func (k CoroutineKind) IsAsyncDesugaring() bool {
	return k.Tag == DesugaredCoroutine && (k.Desugaring == DesugarAsync || k.Desugaring == DesugarAsyncGen)
}

func (d CoroutineDesugaring) String() string {
	return [...]string{"async ", "gen ", "async gen "}[d]
}

func (s CoroutineSource) String() string {
	return [...]string{"block", "closure body", "fn body"}[s]
}

func (k CoroutineKind) String() string {
	switch k.Tag {
	case DesugaredCoroutine:
		return k.Desugaring.String() + k.Source.String()
	case PlainCoroutine:
		return "coroutine"
	}
	return "not a coroutine"
}
