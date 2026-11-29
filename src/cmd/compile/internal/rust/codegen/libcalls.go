package codegen

import "cmd/compile/internal/rust/middle"

// provideLibcallSymbols installs the backend_libcall_symbols provider.
func provideLibcallSymbols() {
	middle.BackendLibcallSymbolsQuery.Provide(func(*middle.Ctxt, struct{}) []string {
		return libcallSymbols
	})
}
