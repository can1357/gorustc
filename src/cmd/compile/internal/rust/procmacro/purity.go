package procmacro

import (
	"strconv"
	"strings"
)

// PurityClass says what a proc-macro crate's outputs may depend on, which
// decides how its expansions can be reused across compiles (design C2):
//
//   - PurityPure: the output of an invocation is a function of its input
//     tokens (with spans), the macro, and the environment variables listed
//     with the class. Each invocation can be cached on its own.
//   - PurityStateful: the output of invocation k may also depend on
//     invocations 0..k-1 of the same crate (process-global state, e.g.
//     napi-derive's registries and counters), but on nothing outside the
//     invocation sequence and the listed environment. Reuse needs the
//     replay log of a [Session] (prefix replay).
//   - PurityUncached: the output may depend on things no key captures
//     (files read at expansion time, directory listings, the environment
//     at large, side effects that must happen). Always run live. Unknown
//     crates are in this class: only audited crates are ever reused.
type PurityClass uint8

const (
	PurityUncached PurityClass = iota
	PurityStateful
	PurityPure
)

func (c PurityClass) String() string {
	switch c {
	case PurityUncached:
		return "uncached"
	case PurityStateful:
		return "stateful"
	case PurityPure:
		return "pure"
	}
	return "PurityClass(" + strconv.Itoa(int(c)) + ")"
}

// EnvAll in a class's environment list means the output may read any
// variable (e.g. paste's `env!` segments name the variable in the input):
// a key must cover the whole environment.
const EnvAll = "*"

// purityEntry is one audited proc-macro crate version range.
type purityEntry struct {
	crate string // crate name, `-` normalized to `_`
	// [min, max): versions the audit covers.
	min, max [3]int
	class    PurityClass
	// env lists the variables the output may depend on.
	env []string
	// uncachedIf lists variables that, when set to a non-empty value, make
	// the macro have side effects (files written) that must not be skipped.
	uncachedIf []string
	// bodyInsensitive lists attribute macros whose output on a `fn` item
	// depends on the signature only and normally contains the body group
	// verbatim. It only allows the caller's fill-time check to run.
	bodyInsensitive []string
}

// purityTable is audited by reading each crate's source (and its
// codegen helper crates) at the given versions for process-global mutable
// state (statics with interior mutability, thread_local!, lazy_static!),
// environment reads, file system access and other inputs. Everything not
// listed is PurityUncached.
var purityTable = []purityEntry{
	{crate: "asn1_rs_derive", min: v(0, 5, 0), max: v(0, 7, 0), class: PurityPure},
	{crate: "asn1_rs_impl", min: v(0, 2, 0), max: v(0, 3, 0), class: PurityPure},
	{crate: "async_recursion", min: v(1, 0, 0), max: v(2, 0, 0), class: PurityPure, bodyInsensitive: []string{"async_recursion"}},
	{crate: "async_trait", min: v(0, 1, 0), max: v(0, 2, 0), class: PurityPure, bodyInsensitive: []string{"async_trait"}},
	{crate: "bytecheck_derive", min: v(0, 8, 0), max: v(0, 9, 0), class: PurityPure},
	{crate: "bytemuck_derive", min: v(1, 0, 0), max: v(2, 0, 0), class: PurityPure},
	{crate: "clap_derive", min: v(4, 0, 0), max: v(5, 0, 0), class: PurityPure, env: []string{"CARGO_PKG_NAME"}},
	{crate: "data_encoding_macro_internal", min: v(0, 1, 0), max: v(0, 2, 0), class: PurityPure},
	{crate: "derive_builder_macro", min: v(0, 20, 0), max: v(0, 21, 0), class: PurityPure},
	{crate: "displaydoc", min: v(0, 2, 0), max: v(0, 3, 0), class: PurityPure},
	{crate: "enumflags2_derive", min: v(0, 7, 0), max: v(0, 8, 0), class: PurityPure},
	{crate: "futures_macro", min: v(0, 3, 0), max: v(0, 4, 0), class: PurityPure},
	{crate: "logos_derive", min: v(0, 15, 0), max: v(0, 17, 0), class: PurityPure},
	{crate: "macro_rules_attribute_proc_macro", min: v(0, 2, 0), max: v(0, 3, 0), class: PurityPure},
	{crate: "monostate_impl", min: v(0, 1, 0), max: v(0, 2, 0), class: PurityPure},
	{crate: "multiversion_no_op", min: v(1, 0, 0), max: v(2, 0, 0), class: PurityPure},
	{crate: "munge_macro", min: v(0, 4, 0), max: v(0, 5, 0), class: PurityPure},
	// napi-derive 3.x: REGISTER_INDEX / STRUCTS / ATTRS / GENERATOR_STRUCT
	// (crate-global, consulted by later invocations), napi-derive-backend's
	// NAPI_IMPL_ID; typedef files are written when the TYPE_DEF variables
	// are set.
	{crate: "napi_derive", min: v(3, 0, 0), max: v(4, 0, 0), class: PurityStateful,
		env:             []string{"CARGO_PKG_NAME", "CARGO_BIN_NAME"},
		uncachedIf:      []string{"NAPI_TYPE_DEF_TMP_FOLDER", "TYPE_DEF_TMP_PATH"},
		bodyInsensitive: []string{"napi"}},
	{crate: "paste", min: v(1, 0, 0), max: v(2, 0, 0), class: PurityPure, env: []string{EnvAll}},
	{crate: "phf_macros", min: v(0, 11, 0), max: v(0, 15, 0), class: PurityPure},
	{crate: "prost_derive", min: v(0, 12, 0), max: v(0, 15, 0), class: PurityPure},
	{crate: "ptr_meta_derive", min: v(0, 3, 0), max: v(0, 4, 0), class: PurityPure},
	{crate: "pulley_macros", min: v(36, 0, 0), max: v(37, 0, 0), class: PurityPure},
	{crate: "ref_cast_impl", min: v(1, 0, 0), max: v(2, 0, 0), class: PurityPure},
	{crate: "rkyv_derive", min: v(0, 8, 0), max: v(0, 9, 0), class: PurityPure},
	{crate: "rustversion", min: v(1, 0, 0), max: v(2, 0, 0), class: PurityPure, env: []string{"CARGO_PKG_NAME"}},
	{crate: "schemars_derive", min: v(1, 0, 0), max: v(2, 0, 0), class: PurityPure},
	{crate: "seq_macro", min: v(0, 3, 0), max: v(0, 4, 0), class: PurityPure},
	{crate: "serde_derive", min: v(1, 0, 0), max: v(2, 0, 0), class: PurityPure},
	{crate: "serde_repr", min: v(0, 1, 0), max: v(0, 2, 0), class: PurityPure},
	{crate: "strum_macros", min: v(0, 26, 0), max: v(0, 29, 0), class: PurityPure, env: []string{"STRUM_DEBUG"}},
	{crate: "thiserror_impl", min: v(1, 0, 0), max: v(3, 0, 0), class: PurityPure},
	{crate: "time_macros", min: v(0, 2, 0), max: v(0, 3, 0), class: PurityPure},
	{crate: "tokio_macros", min: v(2, 0, 0), max: v(3, 0, 0), class: PurityPure, bodyInsensitive: []string{"main", "test"}},
	{crate: "tracing_attributes", min: v(0, 1, 0), max: v(0, 2, 0), class: PurityPure, bodyInsensitive: []string{"instrument"}},
	{crate: "wasmtime_internal_c_api_macros", min: v(36, 0, 0), max: v(37, 0, 0), class: PurityPure},
	{crate: "wasmtime_internal_versioned_export_macros", min: v(36, 0, 0), max: v(37, 0, 0), class: PurityPure},
	{crate: "yoke_derive", min: v(0, 7, 0), max: v(0, 9, 0), class: PurityPure},
	{crate: "zbus_macros", min: v(5, 0, 0), max: v(7, 0, 0), class: PurityPure},
	{crate: "zerocopy_derive", min: v(0, 8, 0), max: v(0, 9, 0), class: PurityPure},
	{crate: "zerofrom_derive", min: v(0, 1, 0), max: v(0, 2, 0), class: PurityPure},
	{crate: "zerovec_derive", min: v(0, 10, 0), max: v(0, 12, 0), class: PurityPure},
	{crate: "zvariant_derive", min: v(5, 0, 0), max: v(6, 0, 0), class: PurityPure},
	// Audited and found to read files at expansion time (always live):
	// include_dir_macros (directory trees), pest_derive (grammar files),
	// wayland_scanner (protocol XML), zbus_lockstep_macros (XML dirs).
}

func v(a, b, c int) [3]int { return [3]int{a, b, c} }

// parseVersion parses the numeric part of a semver version ("1.0.229",
// "0.3.0-alpha.1" -> 0.3.0).
func parseVersion(s string) ([3]int, bool) {
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return [3]int{}, false
	}
	var out [3]int
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return [3]int{}, false
		}
		out[i] = n
	}
	return out, true
}

func versionLess(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

func lookupPurity(crate, version string) *purityEntry {
	crate = strings.ReplaceAll(crate, "-", "_")
	ver, ok := parseVersion(version)
	if !ok {
		return nil
	}
	for i := range purityTable {
		e := &purityTable[i]
		if e.crate == crate && !versionLess(ver, e.min) && versionLess(ver, e.max) {
			return e
		}
	}
	return nil
}

// ClassOf returns the purity class of a proc-macro crate version (crate
// name with `-` or `_`, cargo package version) and the environment
// variables its outputs may depend on ([EnvAll] for any). Unknown crates,
// versions outside the audited ranges, and path dependencies without a
// version are PurityUncached.
func ClassOf(crate, version string) (PurityClass, []string) {
	e := lookupPurity(crate, version)
	if e == nil {
		return PurityUncached, nil
	}
	return e.class, e.env
}

// ClassOfEnv is ClassOf for a crate whose expansions run with the
// environment lookup: classes are downgraded to PurityUncached when a
// variable that turns on side effects (files written by the macro) is set.
func ClassOfEnv(crate, version string, lookup func(string) string) (PurityClass, []string) {
	e := lookupPurity(crate, version)
	if e == nil {
		return PurityUncached, nil
	}
	for _, k := range e.uncachedIf {
		if lookup(k) != "" {
			return PurityUncached, nil
		}
	}
	return e.class, e.env
}

// BodyInsensitive reports whether attribute macro `macro` of the crate is
// audited as depending only on the signature of a `fn` item and keeping
// its body group verbatim. It only permits the caller's fill-time check
// (the live output contains the input body group with its original
// spans); it never replaces it.
func BodyInsensitive(crate, version, macro string) bool {
	e := lookupPurity(crate, version)
	if e == nil {
		return false
	}
	for _, m := range e.bodyInsensitive {
		if m == macro {
			return true
		}
	}
	return false
}
