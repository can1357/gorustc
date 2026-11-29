// Package tyutil holds the type-level utilities between trait solving and
// code generation: instance resolution, the specialization graph, vtable
// layout, dyn compatibility, drop glue analysis, impossible predicates,
// ADT sizedness and inhabitedness. It is a port of rustc_ty_utils and of
// the corresponding parts of rustc_trait_selection (specialize, vtable,
// dyn_compatibility) and rustc_middle (inhabitedness, destructors).
//
// The package only provides queries declared in middle/q_tyutil*.go;
// other stages use them through *middle.Ctxt. Call [Provide] once at
// startup to register the providers.
package tyutil

// Provide registers every provider of package tyutil with middle.
func Provide() {
	for _, f := range providers {
		f()
	}
}

// providers are the registration functions of the package's files.
var providers []func()

// recursionLimit is rustc's default `#![recursion_limit]`.
const recursionLimit = 128
