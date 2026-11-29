package driver

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"cmd/compile/internal/rust/session"
)

// runsOnRealRustc is the hybrid-mode delegation rule: it reports whether
// the invocation must be executed verbatim by the real rustc instead of
// gorustc. getenv reads the invocation's environment.
//
// gorustc compiles for exactly one target. Under cargo, every target crate
// compile carries `--target x86_64-unknown-linux-gnu` (gorustc is only used
// with an explicit `--target`), while host compiles (build scripts, proc
// macros and their dependencies) carry no `--target`. The rule, in order:
//
//  1. Version and help requests are answered by gorustc itself.
//  2. Another `--target` is not gorustc's business: delegate.
//  3. An invocation from inside a running build script (cargo exports
//     CARGO_CFG_TARGET_ARCH to build scripts only) is a configuration probe
//     (autocfg, rustc_version, feature detection compiles); its answer must
//     be rustc's, so delegate even when it names our target.
//  4. `--target x86_64-unknown-linux-gnu`: gorustc.
//  5. No `--target`: under cargo (CARGO_CRATE_NAME is set for crate
//     compiles) or for `--print` it is a host request: delegate. Outside
//     cargo, a plain `gorustc foo.rs` compiles for gorustc's target, as rustc
//     defaults to its host.
//
// Pure mode (gorustc also compiles host crates and runs its own proc macros)
// replaces rule 5's host case and rule 3 with "gorustc".
func runsOnRealRustc(inv *Invocation, getenv func(string) string) bool {
	if inv.Version || inv.Help {
		return false
	}
	if inv.Target != "" && inv.Target != TargetTuple {
		return true
	}
	if getenv("CARGO_CFG_TARGET_ARCH") != "" {
		return true
	}
	if inv.Target == TargetTuple {
		return false
	}
	if len(inv.Prints) > 0 {
		return true
	}
	return getenv("CARGO_CRATE_NAME") != ""
}

// delegate runs the invocation through the real rustc and returns its exit
// code; it does not return when it can replace the process.
//
// A proc-macro compile runs as a child so that a sidecar manifest can be
// written next to the host shared object once rustc succeeded: final
// compiles load it to learn the proc macro's root file and edition, which
// the .so does not tell.
func delegate(inv *Invocation) int {
	rustc := realRustc()
	if inv.hasCrateType(session.CrateProcMacro) && len(inv.Prints) == 0 {
		cmd := exec.Command(rustc, inv.RawArgs...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				return ee.ExitCode()
			}
			fmt.Fprintf(os.Stderr, "error: gorustc: running %s: %v\n", rustc, err)
			return 1
		}
		if err := writeProcMacroSidecar(inv); err != nil {
			fmt.Fprintf(os.Stderr, "error: gorustc: %v\n", err)
			return 1
		}
		return 0
	}
	argv := append([]string{rustc}, inv.RawArgs...)
	err := syscall.Exec(rustc, argv, os.Environ())
	fmt.Fprintf(os.Stderr, "error: gorustc: executing %s: %v\n", rustc, err)
	return 1
}
