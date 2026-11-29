package builtinmac

import (
	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports derive.rs: the `#[derive(...)]` / `#[derive_const(...)]`
// attribute itself. It only validates the attribute and hands the derive
// paths, each with a cfg-evaluated copy of the item, to the driver, which
// resolves them and later invokes the individual derives.

// deriveExpander returns the expander of `#[derive]` (isConst false) or
// `#[derive_const]` (isConst true).
func deriveExpander(isConst bool) AttrExpander {
	return func(cx *ExtCtxt, span base.Span, meta *syntax.MetaItem, item Annotatable, _ bool) ([]Annotatable, error) {
		if err := reportBadDeriveTarget(&item, span); err != nil {
			return nil, err
		}
		var derr error
		err := cx.Host.ResolveDerives(func() []DeriveResolution {
			var res []DeriveResolution
			if meta.Kind.Kind == syntax.MetaList {
				for i := range meta.Kind.List {
					mi := &meta.Kind.List[i]
					if mi.Lit != nil {
						derr = errorf(mi.Lit.Span, "expected path to a trait, found literal")
						continue
					}
					if err := reportPathArgs(mi.Item); err != nil && derr == nil {
						derr = err
					}
					res = append(res, DeriveResolution{Path: ClonePath(&mi.Item.Path), IsConst: isConst})
				}
			} else if derr == nil {
				derr = errorf(meta.Span, "malformed `derive` attribute input")
			}
			// Configure and clone the item only when there are derives.
			if len(res) > 0 {
				first, err := cx.Host.CfgEval(item.Clone())
				if err != nil && derr == nil {
					derr = err
				}
				res[0].Item = first
				for i := 1; i < len(res); i++ {
					res[i].Item = first.Clone()
				}
			}
			return res
		})
		if err != nil {
			return nil, err
		}
		if derr != nil {
			return nil, derr
		}
		return []Annotatable{item}, nil
	}
}

// reportBadDeriveTarget rejects derives on anything but structs, enums and
// unions (as items or item statements).
func reportBadDeriveTarget(item *Annotatable, span base.Span) error {
	var kind syntax.ItemKind
	switch item.Kind {
	case AnnItem:
		kind = item.Item.Kind
	case AnnStmt:
		if si, ok := item.Stmt.Kind.(*syntax.StmtItem); ok {
			kind = si.Item.Kind
		}
	}
	switch kind.(type) {
	case *syntax.ItemStruct, *syntax.ItemEnum, *syntax.ItemUnion:
		return nil
	}
	return errorf(span, "`derive` may only be applied to `struct`s, `enum`s and `union`s")
}

// reportPathArgs rejects `#[derive(Debug = "value", Debug(abc))]`.
func reportPathArgs(meta *syntax.MetaItem) error {
	switch meta.Kind.Kind {
	case syntax.MetaList:
		return errorf(meta.Span, "traits in `#[derive(...)]` don't accept arguments")
	case syntax.MetaNameValue:
		return errorf(meta.Span, "traits in `#[derive(...)]` don't accept values")
	}
	return nil
}
