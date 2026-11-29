package session

// DepInfo is what a crate's compilation read, as rustc's write_out_deps
// lists it in the dep-info file cargo uses for freshness.
type DepInfo struct {
	// Files are local file names as rustc spells them (the root as given
	// on the command line, module and include!d files joined onto it, then
	// include_str!/include_bytes! targets and proc-macro tracked paths),
	// in rustc's order, without duplicates. Relative names resolve against
	// Crate.WorkDir.
	Files []string
	// Env lists the environment variables read through env!/option_env!
	// and proc-macro tracking, sorted by name, with the value seen.
	Env []EnvDep
}

// EnvDep is one `# env-dep:` entry: Value is meaningful only when Set.
type EnvDep struct {
	Name  string
	Value string
	Set   bool
}
