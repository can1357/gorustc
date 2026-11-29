package builtinmac

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports global_allocator.rs, alloc_error_handler.rs and the
// allocator method table of rustc_ast::expand::allocator.

// allocatorTy is an argument or return type of an allocator shim method
// (rustc's AllocatorTy).
type allocatorTy uint8

const (
	allocTyLayout allocatorTy = iota
	allocTyNever
	allocTyPtr
	allocTyResultPtr
	allocTyUnit
	allocTyUsize
)

type allocatorMethodInput struct {
	name string
	ty   allocatorTy
}

type allocatorMethod struct {
	name   string
	inputs []allocatorMethodInput
	output allocatorTy
}

// allocatorMethods is rustc's ALLOCATOR_METHODS, in order.
var allocatorMethods = [...]allocatorMethod{
	{"alloc", []allocatorMethodInput{{"layout", allocTyLayout}}, allocTyResultPtr},
	{"dealloc", []allocatorMethodInput{{"ptr", allocTyPtr}, {"layout", allocTyLayout}}, allocTyUnit},
	{"realloc", []allocatorMethodInput{{"ptr", allocTyPtr}, {"layout", allocTyLayout}, {"new_size", allocTyUsize}}, allocTyResultPtr},
	{"alloc_zeroed", []allocatorMethodInput{{"layout", allocTyLayout}}, allocTyResultPtr},
}

// GlobalFnName is the symbol of the shim for allocator method base
// (rustc's `global_fn_name`).
func GlobalFnName(base string) string { return "__rust_" + base }

// expandGlobalAllocator is `#[global_allocator]` on a static: it keeps the
// static and adds `const _: () = { <__rust_alloc and friends> };`.
func expandGlobalAllocator(cx *ExtCtxt, _ base.Span, meta *syntax.MetaItem, item Annotatable, _ bool) ([]Annotatable, error) {
	if err := checkBuiltinMacroAttribute(meta, "global_allocator"); err != nil {
		return nil, err
	}
	it, isStmt := annotatedItem(&item)
	var static *syntax.StaticItem
	if it != nil {
		static, _ = it.Kind.(*syntax.StaticItem)
	}
	if static == nil {
		return nil, errorf(item.Span(), "allocators must be statics")
	}
	for _, a := range it.Attrs {
		if a.HasName("thread_local") {
			return nil, errorf(it.Span, "allocators cannot be `#[thread_local]`")
		}
	}
	span := cx.WithDefSiteCtxt(it.Span)
	f := allocFnFactory{span: span, tySpan: cx.WithDefSiteCtxt(static.Ty.Span), global: static.Ident, cx: cx}
	stmts := make([]*syntax.Stmt, len(allocatorMethods))
	for i := range allocatorMethods {
		stmts[i] = f.allocatorFn(&allocatorMethods[i])
	}
	constItem := cx.ItemConstUnderscore(span, cx.Block(span, stmts))
	return []Annotatable{item, cx.wrapLike(isStmt, span, constItem)}, nil
}

// annotatedItem returns the item of an item or item-statement annotatable.
func annotatedItem(a *Annotatable) (*syntax.Item, bool) {
	switch a.Kind {
	case AnnItem:
		return a.Item, false
	case AnnStmt:
		if si, ok := a.Stmt.Kind.(*syntax.StmtItem); ok {
			return si.Item, true
		}
	}
	return nil, false
}

// wrapLike wraps a generated item as a statement when the annotated node
// was a statement.
func (cx *ExtCtxt) wrapLike(isStmt bool, span base.Span, it *syntax.Item) Annotatable {
	if isStmt {
		return StmtAnnotatable(cx.StmtItem(span, it))
	}
	return ItemAnnotatable(it)
}

// allocFnFactory generates the allocator shims (rustc's AllocFnFactory).
type allocFnFactory struct {
	span, tySpan base.Span
	global       base.Ident
	cx           *ExtCtxt
}

func (f *allocFnFactory) allocatorFn(m *allocatorMethod) *syntax.Stmt {
	cx := f.cx
	var abiArgs []*syntax.Param
	args := make([]*syntax.Expr, 0, len(m.inputs)+1)
	for _, in := range m.inputs {
		args = append(args, f.argTy(in, &abiArgs))
	}
	result := f.callAllocator(m.name, args)
	decl := cx.FnDecl(abiArgs, syntax.FnRetTy{Ty: f.retTy(m.output)})
	header := syntax.FnHeader{Safety: syntax.Safety{Kind: syntax.SafetyUnsafe, Span: f.span}}
	sig := syntax.FnSig{Decl: decl, Header: header, Span: f.span}
	fn := cx.ItemFn(sig, ident(GlobalFnName(m.name), f.span), syntax.Generics{}, cx.BlockExpr(result))
	it := cx.Item(f.span, f.attrs(m), fn)
	return cx.StmtItem(f.tySpan, it)
}

func (f *allocFnFactory) callAllocator(method string, args []*syntax.Expr) *syntax.Expr {
	cx := f.cx
	m := cx.ExprPath(cx.StdPath(f.tySpan, "alloc", "GlobalAlloc", method))
	allocator := cx.ExprAddrOf(f.tySpan, cx.ExprPath(cx.PathIdent(f.tySpan, f.global)))
	return cx.ExprCall(f.tySpan, m, append([]*syntax.Expr{allocator}, args...))
}

func (f *allocFnFactory) attrs(m *allocatorMethod) []*syntax.Attribute {
	var name string
	switch m.name {
	case "alloc":
		name = "rustc_allocator"
	case "dealloc":
		name = "rustc_deallocator"
	case "realloc":
		name = "rustc_reallocator"
	case "alloc_zeroed":
		name = "rustc_allocator_zeroed"
	default:
		base.Bugf("unknown allocator method %s", m.name)
	}
	return []*syntax.Attribute{f.cx.AttrWord("rustc_std_internal_symbol", f.span), f.cx.AttrWord(name, f.span)}
}

func (f *allocFnFactory) argTy(in allocatorMethodInput, args *[]*syntax.Param) *syntax.Expr {
	cx := f.cx
	switch in.ty {
	case allocTyLayout:
		*args = append(*args, cx.Param(f.span, "size", f.usize()), cx.Param(f.span, "align", f.ptrAlignment()))
		layoutNew := cx.ExprPath(cx.StdPath(f.span, "alloc", "Layout", "from_size_alignment_unchecked"))
		return cx.ExprCall(f.span, layoutNew, []*syntax.Expr{cx.ExprName(f.span, "size"), cx.ExprName(f.span, "align")})
	case allocTyPtr:
		*args = append(*args, cx.Param(f.span, in.name, f.ptrU8()))
		return cx.ExprName(f.span, in.name)
	case allocTyUsize:
		*args = append(*args, cx.Param(f.span, in.name, f.usize()))
		return cx.ExprName(f.span, in.name)
	}
	base.Bugf("can't convert AllocatorTy to an argument")
	return nil
}

func (f *allocFnFactory) retTy(t allocatorTy) *syntax.Ty {
	switch t {
	case allocTyResultPtr:
		return f.ptrU8()
	case allocTyUnit:
		return f.cx.TyUnit(f.span)
	}
	base.Bugf("can't convert `AllocatorTy` to an output")
	return nil
}

func (f *allocFnFactory) usize() *syntax.Ty { return f.cx.TyName(f.span, "usize") }

func (f *allocFnFactory) ptrAlignment() *syntax.Ty {
	return f.cx.TyPath(f.cx.StdPath(f.span, "mem", "Alignment"))
}

func (f *allocFnFactory) ptrU8() *syntax.Ty {
	return f.cx.TyPtr(f.span, f.cx.TyName(f.span, "u8"), syntax.MutMut)
}

// expandAllocErrorHandler is `#[alloc_error_handler]` on a function: it
// keeps the function and adds
// `const _: () = { unsafe fn __rust_alloc_error_handler(size, align) -> ! {..} };`.
func expandAllocErrorHandler(cx *ExtCtxt, _ base.Span, meta *syntax.MetaItem, item Annotatable, _ bool) ([]Annotatable, error) {
	if err := checkBuiltinMacroAttribute(meta, "alloc_error_handler"); err != nil {
		return nil, err
	}
	it, isStmt := annotatedItem(&item)
	var fn *syntax.Fn
	if it != nil {
		fn, _ = it.Kind.(*syntax.Fn)
	}
	if fn == nil {
		return nil, errorf(item.Span(), "alloc_error_handler must be a function")
	}
	span := cx.WithDefSiteCtxt(it.Span)
	sigSpan := cx.WithDefSiteCtxt(fn.Sig.Span)
	stmts := []*syntax.Stmt{generateAllocErrorHandler(cx, fn.Ident, span, sigSpan)}
	constItem := cx.ItemConstUnderscore(span, cx.Block(span, stmts))
	return []Annotatable{item, cx.wrapLike(isStmt, span, constItem)}, nil
}

// generateAllocErrorHandler builds
//
//	#[rustc_std_internal_symbol]
//	unsafe fn __rust_alloc_error_handler(size: usize, align: usize) -> ! {
//	    handler(core::alloc::Layout::from_size_align_unchecked(size, align))
//	}
func generateAllocErrorHandler(cx *ExtCtxt, handler base.Ident, span, sigSpan base.Span) *syntax.Stmt {
	layoutNew := cx.ExprPath(cx.StdPath(span, "alloc", "Layout", "from_size_align_unchecked"))
	layout := cx.ExprCall(span, layoutNew, []*syntax.Expr{cx.ExprName(span, "size"), cx.ExprName(span, "align")})
	call := cx.ExprCallIdent(sigSpan, handler, []*syntax.Expr{layout})
	never := syntax.FnRetTy{Ty: cx.Ty(span, &syntax.TyNever{})}
	params := []*syntax.Param{cx.Param(span, "size", cx.TyName(span, "usize")), cx.Param(span, "align", cx.TyName(span, "usize"))}
	header := syntax.FnHeader{Safety: syntax.Safety{Kind: syntax.SafetyUnsafe, Span: span}}
	sig := syntax.FnSig{Decl: cx.FnDecl(params, never), Header: header, Span: span}
	fn := cx.ItemFn(sig, ident(GlobalFnName("alloc_error_handler"), span), syntax.Generics{}, cx.BlockExpr(call))
	it := cx.Item(span, []*syntax.Attribute{cx.AttrWord("rustc_std_internal_symbol", span)}, fn)
	return cx.StmtItem(sigSpan, it)
}
