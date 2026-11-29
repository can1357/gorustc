package ty

import (
	"strconv"
	"strings"

	"cmd/compile/internal/rust/base"
)

// DefPathDataKind is the variant of a [DefPathData] (rustc
// rustc_hir::definitions::DefPathData).
type DefPathDataKind uint8

const (
	DPCrateRoot DefPathDataKind = iota
	DPImpl
	DPForeignMod
	DPUse
	DPGlobalAsm
	DPTypeNs
	DPValueNs
	DPMacroNs
	DPLifetimeNs
	DPClosure
	DPCtor
	DPAnonConst
	DPOpaqueTy
	DPOpaqueLifetime
	DPAnonAssocTy
	DPSyntheticCoroutineBody
	DPNestedStatic
)

var dpNamespaces = [...]string{
	DPCrateRoot: "crate", DPImpl: "impl", DPForeignMod: "extern", DPUse: "use",
	DPGlobalAsm: "global_asm", DPClosure: "closure", DPCtor: "constructor",
	DPAnonConst: "constant", DPOpaqueTy: "opaque", DPAnonAssocTy: "anon_assoc",
	DPSyntheticCoroutineBody: "synthetic", DPNestedStatic: "nested",
}

// DefPathData is one component of a definition path: its kind and, for
// named kinds (TypeNs, ValueNs, MacroNs, LifetimeNs, OpaqueLifetime) and
// AnonAssocTy (the method name), a name.
type DefPathData struct {
	Kind DefPathDataKind
	Name string
}

// IsNamed reports whether the component has a user-visible name.
func (d DefPathData) IsNamed() bool {
	switch d.Kind {
	case DPTypeNs, DPValueNs, DPMacroNs, DPLifetimeNs, DPOpaqueLifetime:
		return true
	}
	return false
}

// OptName returns the name of a named component (rustc get_opt_name).
func (d DefPathData) OptName() (string, bool) {
	if d.IsNamed() {
		return d.Name, true
	}
	return "", false
}

// Namespace returns the pseudo-namespace of an anonymous component, e.g.
// "closure".
func (d DefPathData) Namespace() string { return dpNamespaces[d.Kind] }

// String formats the component as rustc's Display does: the name, or
// `{{namespace}}` for anonymous components (legacy `{{closure}}` form used
// by type_name).
func (d DefPathData) String() string {
	if d.IsNamed() {
		return d.Name
	}
	return "{{" + dpNamespaces[d.Kind] + "}}"
}

// DisambiguatedDefPathData is a path component with the disambiguator
// distinguishing siblings with the same data.
type DisambiguatedDefPathData struct {
	Data          DefPathData
	Disambiguator uint32
}

// AsSym formats the component as rustc's as_sym: `name` (or `name#N` when
// verbose and N != 0), and `{namespace#N}` for anonymous components.
func (d DisambiguatedDefPathData) AsSym(verbose bool) string {
	if d.Data.IsNamed() {
		if verbose && d.Disambiguator != 0 {
			return d.Data.Name + "#" + strconv.FormatUint(uint64(d.Disambiguator), 10)
		}
		return d.Data.Name
	}
	s := "{" + dpNamespaces[d.Data.Kind] + "#" + strconv.FormatUint(uint64(d.Disambiguator), 10) + "}"
	if d.Data.Kind == DPAnonAssocTy {
		return d.Data.Name + "::" + s
	}
	return s
}

// DefKey locates a definition: its parent (base.InvalidDefIndex for the
// crate root) and its own path component.
type DefKey struct {
	Parent base.DefIndex
	Data   DisambiguatedDefPathData
}

// DefPath is the path from a crate root to a definition.
type DefPath struct {
	Krate base.CrateNum
	Data  []DisambiguatedDefPathData
}

// StringNoCrateVerbose formats the path as rustc's
// to_string_no_crate_verbose: `::a::b::{closure#0}`.
func (p DefPath) StringNoCrateVerbose() string {
	var b strings.Builder
	for _, d := range p.Data {
		b.WriteString("::")
		b.WriteString(d.AsSym(true))
	}
	return b.String()
}

// FilenameFriendlyNoCrate formats the path joined by '-' (rustc
// to_filename_friendly_no_crate).
func (p DefPath) FilenameFriendlyNoCrate() string {
	var b strings.Builder
	for i, d := range p.Data {
		if i > 0 {
			b.WriteByte('-')
		}
		b.WriteString(d.AsSym(true))
	}
	return b.String()
}
