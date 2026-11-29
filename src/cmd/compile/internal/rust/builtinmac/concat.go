package builtinmac

import (
	"strconv"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/syntax"
)

// This file ports concat.rs and concat_bytes.rs.

// expandConcat expands `concat!(...)` to one string literal concatenating
// the (eagerly expanded) literal arguments.
func expandConcat(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	es, err := cx.getExprsFromTTs(ts)
	if err != nil {
		return nil, err
	}
	var acc []byte
	var firstErr error
	var missing []base.Span
	for _, e := range es {
		switch k := e.Kind.(type) {
		case *syntax.ExprLit:
			v, lerr := syntax.LitValueFromToken(k.Lit)
			if lerr != nil {
				firstErr = errorf(e.Span, "%s", lerr.Error())
				continue
			}
			switch v.Kind {
			case syntax.LvStr, syntax.LvFloat:
				acc = append(acc, v.Str...)
			case syntax.LvChar:
				acc = append(acc, string(v.Char)...)
			case syntax.LvInt:
				acc = append(acc, v.Int.String()...)
			case syntax.LvBool:
				acc = strconv.AppendBool(acc, v.Bool)
			case syntax.LvCStr:
				firstErr = errorf(e.Span, "cannot concatenate a C string literal")
			case syntax.LvByte, syntax.LvByteStr:
				firstErr = errorf(e.Span, "cannot concatenate a byte string literal")
			}
		case *syntax.ExprUnary:
			l, ok := k.Expr.Kind.(*syntax.ExprLit)
			if k.Op != syntax.UnNeg || !ok {
				missing = append(missing, e.Span)
				continue
			}
			v, lerr := syntax.LitValueFromToken(l.Lit)
			switch {
			case lerr != nil:
				firstErr = errorf(e.Span, "%s", lerr.Error())
			case v.Kind == syntax.LvInt:
				acc = append(append(acc, '-'), v.Int.String()...)
			case v.Kind == syntax.LvFloat:
				acc = append(append(acc, '-'), v.Str...)
			default:
				missing = append(missing, e.Span)
			}
		case *syntax.ExprIncludedBytes:
			firstErr = errorf(e.Span, "cannot concatenate a byte string literal")
		default:
			missing = append(missing, e.Span)
		}
	}
	if len(missing) > 0 {
		return nil, errorf(missing[0], "expected a literal")
	}
	if firstErr != nil {
		return nil, firstErr
	}
	sp = cx.WithDefSiteCtxt(sp)
	return EagerExpr(cx.ExprStr(sp, string(acc))), nil
}

// expandConcatBytes expands `concat_bytes!(...)` to one byte string literal.
func expandConcatBytes(cx *ExtCtxt, sp base.Span, ts syntax.TokenStream) (MacResult, error) {
	es, err := cx.getExprsFromTTs(ts)
	if err != nil {
		return nil, err
	}
	var acc []byte
	var firstErr error
	var missing []base.Span
	setErr := func(err error) {
		if firstErr == nil {
			firstErr = err
		}
	}
	for _, e := range es {
		switch k := e.Kind.(type) {
		case *syntax.ExprArray:
			for _, el := range k.Elems {
				if b, ok := concatBytesArrayElement(el, setErr, &missing); ok {
					acc = append(acc, b)
				}
			}
		case *syntax.ExprRepeat:
			n, ok := k.Count.Value.Kind.(*syntax.ExprLit)
			var count base.Uint128
			if ok {
				v, lerr := syntax.LitValueFromToken(n.Lit)
				ok = lerr == nil && v.Kind == syntax.LvInt
				count = v.Int
			}
			if !ok {
				firstErr = errorf(k.Count.Value.Span, "repeat count is not a positive number")
				continue
			}
			if b, ok := concatBytesArrayElement(k.Elem, setErr, &missing); ok {
				if count.Hi != 0 || count.Lo > 1<<32 {
					base.Unsupportedf(e.Span, "concat_bytes! repeat count %s too large", count.String())
				}
				for i := uint64(0); i < count.Lo; i++ {
					acc = append(acc, b)
				}
			}
		case *syntax.ExprLit:
			v, lerr := syntax.LitValueFromToken(k.Lit)
			switch {
			case lerr == nil && v.Kind == syntax.LvByte:
				acc = append(acc, v.Byte)
			case lerr == nil && v.Kind == syntax.LvByteStr:
				acc = append(acc, v.Bytes...)
			default:
				setErr(concatBytesInvalidType(k.Lit, e.Span, false))
			}
		case *syntax.ExprIncludedBytes:
			acc = append(acc, k.Bytes...)
		default:
			missing = append(missing, e.Span)
		}
	}
	if len(missing) > 0 {
		return nil, errorf(missing[0], "expected a byte literal")
	}
	if firstErr != nil {
		return nil, firstErr
	}
	sp = cx.WithDefSiteCtxt(sp)
	return EagerExpr(cx.ExprByteStr(sp, acc)), nil
}

// concatBytesArrayElement returns expr as a single byte if it is one
// (rustc's `handle_array_element`).
func concatBytesArrayElement(expr *syntax.Expr, setErr func(error), missing *[]base.Span) (byte, bool) {
	switch k := expr.Kind.(type) {
	case *syntax.ExprLit:
		v, lerr := syntax.LitValueFromToken(k.Lit)
		if lerr == nil {
			switch v.Kind {
			case syntax.LvInt:
				if (v.IntTy.Kind == syntax.LitIntUnsuffixed ||
					(v.IntTy.Kind == syntax.LitIntUnsigned && v.IntTy.Uint == syntax.U8)) &&
					v.Int.Hi == 0 && v.Int.Lo <= 255 {
					return byte(v.Int.Lo), true
				}
			case syntax.LvByte:
				return v.Byte, true
			case syntax.LvByteStr:
				setErr(errorf(expr.Span, "cannot concatenate doubly nested array"))
				return 0, false
			}
		}
		setErr(concatBytesInvalidType(k.Lit, expr.Span, true))
	case *syntax.ExprArray, *syntax.ExprRepeat, *syntax.ExprIncludedBytes:
		setErr(errorf(expr.Span, "cannot concatenate doubly nested array"))
	default:
		*missing = append(*missing, expr.Span)
	}
	return 0, false
}

// concatBytesInvalidType is rustc's `invalid_type_err` without
// suggestions.
func concatBytesInvalidType(l syntax.Lit, span base.Span, nested bool) error {
	v, lerr := syntax.LitValueFromToken(l)
	if lerr != nil {
		return errorf(span, "%s", lerr.Error())
	}
	kind := ""
	switch v.Kind {
	case syntax.LvCStr:
		kind = "C string"
	case syntax.LvChar:
		kind = "character"
	case syntax.LvStr:
		kind = "string"
	case syntax.LvFloat:
		kind = "float"
	case syntax.LvBool:
		kind = "boolean"
	case syntax.LvInt:
		if !nested {
			kind = "numeric"
		} else if v.IntTy.Kind == syntax.LitIntUnsuffixed || (v.IntTy.Kind == syntax.LitIntUnsigned && v.IntTy.Uint == syntax.U8) {
			return errorf(span, "numeric literal is out of bounds")
		} else {
			return errorf(span, "numeric literal is not a `u8`")
		}
	default:
		base.Bugf("concat_bytes: unexpected literal kind %d", v.Kind)
	}
	return errorf(span, "cannot concatenate %s literals", kind)
}
