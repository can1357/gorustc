package resolve

import "cmd/compile/internal/rust/syntax"

// Memory: what a frozen crate keeps.
//
// After a crate's expansion completes nothing reads the token streams the
// parser recorded on AST nodes (`Tokens` fields of items, statements,
// expressions, attributes as written): they are the inputs of attribute
// and derive macros and of `#[cfg_eval]`, consumed during expansion only.
// They are sub-slices of the enclosing token streams and would keep whole
// files' token trees alive. dropNodeTokens clears them when the crate is
// frozen (syntax.DropTokens keeps macro arguments, macro bodies and
// attribute arguments, which lowering and the printers read).

// dropNodeTokens clears the recorded token streams of the crate's AST.
// Called once, by the crate's own eager phase, before the crate is
// published.
func (r *Resolver) dropNodeTokens() {
	syntax.DropTokens(r.AST)
}

// releaseEagerTables drops the resolver tables only expansion and import
// resolution use, once the crate is frozen: late resolution, lowering and
// the crate store read none of them.
func (r *Resolver) releaseEagerTables() {
	r.determinedImports, r.indeterminateImports = nil, nil
	r.containersDerivingCopy, r.containersDerivingOrd = nil, nil
	r.deriveData = nil
	r.invocationParents = nil
	r.implTraitNames = nil
	r.fieldNames.dir.Store(nil)
	r.procMacroStubs = nil
	r.globDelegationInvocIds = nil
	r.implUnexpandedInvocations, r.implBindingKeys = nil, nil
	r.pendingPatTyConsts = nil
	for _, m := range r.localModules {
		m.globImporters = nil
		m.unexpandedInvocations = nil
	}
}
