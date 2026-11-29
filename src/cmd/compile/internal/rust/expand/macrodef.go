package expand

import (
	"fmt"

	"cmd/compile/internal/rust/base"
	"cmd/compile/internal/rust/mbe"
	"cmd/compile/internal/rust/syntax"
)

// CompileDeclarativeMacro converts a `macro_rules!` or `macro` definition
// into a syntax extension (rustc's `compile_declarative_macro` together
// with `SyntaxExtension::new`). ident, attrs and span are the definition
// item's name, attributes and span; edition is the defining crate's
// edition. It returns the number of rules (0 for builtins).
//
// For a `#[rustc_builtin_macro]` definition the result's BuiltinName is set
// and its Kind is a placeholder: the resolver replaces it with the expander
// registered through [Resolver.RegisterBuiltinMacro] under that name, as
// rustc_resolve's `compile_macro` does.
func CompileDeclarativeMacro(def *syntax.MacroDef, ident base.Ident, attrs []*syntax.Attribute, span base.Span, edition base.Edition) (*SyntaxExtension, int, error) {
	ext, err := NewSyntaxExtension(SyntaxExtensionKind{Tag: ExtBang}, span, nil, edition, ident.Name, attrs)
	if err != nil {
		return nil, 0, err
	}
	if ext.BuiltinName != "" {
		return ext, 0, nil
	}
	d, err := mbe.DefFromAST(def, ident.Name, span, edition, attrs)
	if err != nil {
		return nil, 0, err
	}
	m, err := mbe.Compile(d)
	if err != nil {
		return nil, 0, err
	}
	ext.Kind = SyntaxExtensionKind{Tag: ExtMacroRules, MacroRules: m}
	return ext, m.NumRules(), nil
}

// NewSyntaxExtension is rustc's `SyntaxExtension::new`: an extension of the
// given kind with the properties derived from the definition's attributes
// (`#[allow_internal_unstable]`, `#[allow_internal_unsafe]`,
// `#[macro_export(local_inner_macros)]`, `#[collapse_debuginfo]`,
// `#[rustc_builtin_macro]`). helperAttrs are the helper attributes of a
// proc-macro derive.
func NewSyntaxExtension(kind SyntaxExtensionKind, span base.Span, helperAttrs []string, edition base.Edition, name string, attrs []*syntax.Attribute) (*SyntaxExtension, error) {
	ext := &SyntaxExtension{Kind: kind, Span: span, HelperAttrs: helperAttrs, Edition: edition}
	builtin := false
	for _, a := range attrs {
		if a.Kind != syntax.AttrNormal {
			continue
		}
		n, ok := a.Name()
		if !ok {
			continue
		}
		switch n {
		case "allow_internal_unstable":
			list, _ := a.MetaItemList()
			for i := range list {
				if list[i].Item != nil {
					if f, ok := list[i].Item.Name(); ok {
						ext.AllowInternalUnstable = append(ext.AllowInternalUnstable, f)
					}
				}
			}
		case "allow_internal_unsafe":
			ext.AllowInternalUnsafe = true
		case "macro_export":
			if list, ok := a.MetaItemList(); ok && syntax.ListContainsName(list, "local_inner_macros") {
				ext.LocalInnerMacros = true
			}
		case "collapse_debuginfo":
			list, _ := a.MetaItemList()
			ext.CollapseDebuginfo = !syntax.ListContainsName(list, "no")
		case "rustc_builtin_macro":
			builtin = true
			bname, helpers, err := parseDeriveLike(a, false)
			if err != nil {
				return nil, err
			}
			if bname == "" {
				bname = name
			}
			ext.BuiltinName = bname
			ext.HelperAttrs = helpers
		}
	}
	if builtin {
		ext.CollapseDebuginfo = true
	}
	return ext, nil
}

// ParseMacroNameAndHelperAttrs parses `#[proc_macro_derive(Name,
// attributes(a, b))]` into the derive's trait name and its helper
// attributes (rustc's `parse_macro_name_and_helper_attrs`, now
// rustc_attr_parsing's `parse_derive_like`).
func ParseMacroNameAndHelperAttrs(attr *syntax.Attribute) (name string, helpers []string, err error) {
	name, helpers, err = parseDeriveLike(attr, true)
	return
}

// parseDeriveLike parses the arguments of `#[proc_macro_derive]` and
// `#[rustc_builtin_macro]`; the name may be omitted only for the latter.
func parseDeriveLike(attr *syntax.Attribute, nameMandatory bool) (string, []string, error) {
	bad := func(format string, args ...any) (string, []string, error) {
		return "", nil, &Error{Span: attr.Span, Msg: fmt.Sprintf(format, args...)}
	}
	if attr.IsWord() && !nameMandatory {
		return "", nil, nil
	}
	list, ok := attr.MetaItemList()
	if !ok {
		return bad("malformed `%s` attribute: expected a list", attr.AttrPath()[0])
	}
	if len(list) == 0 {
		return bad("malformed `%s` attribute: expected at least one argument", attr.AttrPath()[0])
	}
	word := func(mi *syntax.MetaItemInner) (string, bool) {
		if mi.Item == nil || mi.Item.Kind.Kind != syntax.MetaWord {
			return "", false
		}
		n, ok := mi.Item.Name()
		if !ok || syntax.IsPathSegmentKeyword(n) {
			return "", false
		}
		return n, true
	}
	name, ok := word(&list[0])
	if !ok {
		return bad("malformed `%s` attribute: expected an identifier", attr.AttrPath()[0])
	}
	var helpers []string
	if len(list) > 1 {
		al := list[1].Item
		if al == nil || !al.Path.Is("attributes") || al.Kind.Kind != syntax.MetaList {
			return bad("malformed `%s` attribute: expected `attributes(...)`", attr.AttrPath()[0])
		}
		for i := range al.Kind.List {
			h, ok := word(&al.Kind.List[i])
			if !ok {
				return bad("malformed `%s` attribute: expected an identifier", attr.AttrPath()[0])
			}
			helpers = append(helpers, h)
		}
	}
	if len(list) > 2 {
		return bad("malformed `%s` attribute: unexpected argument", attr.AttrPath()[0])
	}
	return name, helpers, nil
}

// Error is an expansion error rustc reports for invalid input.
type Error struct {
	Span base.Span
	Msg  string
}

func (e *Error) Error() string { return e.Msg }

// errorf returns an *Error at sp.
func errorf(sp base.Span, format string, args ...any) error {
	return &Error{Span: sp, Msg: fmt.Sprintf(format, args...)}
}
