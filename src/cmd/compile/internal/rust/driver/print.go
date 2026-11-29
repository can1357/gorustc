package driver

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// printInfo answers `--print` requests in command-line order, porting
// rustc_driver_impl::print_crate_info. gorustc answers the requests that
// describe its own target and outputs (cfg, crate-name, file-names,
// sysroot, target-libdir, host-tuple, split-debuginfo, target-list);
// requests about rustc's target model it does not have its own answer for
// (target-spec-json, target-cpus, check-cfg, ...) are forwarded to the real
// rustc one at a time. `link-args` and `native-static-libs` are answered
// while linking. It reports whether compilation stops after printing, as it
// does when any request other than those two is present.
func (cx *compileContext) printInfo() (stop bool, code int) {
	inv := cx.inv
	sysroot := inv.Sysroot
	if sysroot == "" {
		sysroot = toolchainDir()
	}
	for _, p := range inv.Prints {
		if p.Kind == "link-args" || p.Kind == "native-static-libs" {
			continue
		}
		stop = true
		var out bytes.Buffer
		switch p.Kind {
		case "cfg":
			for _, l := range sortedCfgLines(append(targetCfg(inv.cfgOptions()), inv.Cfgs...)) {
				fmt.Fprintln(&out, l)
			}
		case "crate-name":
			if inv.Input == "" && inv.CrateName == "" {
				cx.reportError(fmt.Errorf("no input filename given"))
				return true, 1
			}
			fmt.Fprintln(&out, inv.crateName())
		case "file-names":
			if inv.Input == "" {
				cx.reportError(fmt.Errorf("no input filename given"))
				return true, 1
			}
			outs := inv.outputFilenames()
			for _, t := range inv.outputCrateTypes() {
				fmt.Fprintln(&out, filepath.Base(outs.defaultLinkPath(t)))
			}
		case "sysroot":
			fmt.Fprintln(&out, sysroot)
		case "target-libdir":
			fmt.Fprintln(&out, filepath.Join(sysroot, "lib", "rustlib", TargetTuple, "lib"))
		case "host-tuple":
			fmt.Fprintln(&out, TargetTuple)
		case "split-debuginfo":
			fmt.Fprint(&out, "off\npacked\nunpacked\n")
		case "target-list":
			fmt.Fprintln(&out, TargetTuple)
		default:
			if c := cx.forwardPrint(p.Kind, &out); c != 0 {
				return true, c
			}
		}
		if p.Path != "" {
			if err := os.WriteFile(cx.abs(p.Path), out.Bytes(), 0o666); err != nil {
				cx.reportError(fmt.Errorf("failed to write `%s`: %v", p.Path, err))
				return true, 1
			}
		} else {
			cx.stdout.Write(out.Bytes())
		}
	}
	return stop, 0
}

// forwardPrint runs the real rustc for one print request, with the
// invocation's other options, and appends its output.
func (cx *compileContext) forwardPrint(kind string, out *bytes.Buffer) int {
	args := []string{"--print=" + kind}
	a := cx.inv.Args
	for i := 0; i < len(a); i++ {
		switch {
		case a[i] == "--print":
			i++
		case strings.HasPrefix(a[i], "--print="):
		default:
			args = append(args, a[i])
		}
	}
	cmd := exec.Command(realRustc(), args...)
	cmd.Stdout, cmd.Stderr = out, cx.stderr
	cmd.Stdin = os.Stdin
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		cx.reportError(fmt.Errorf("gorustc: running %s: %v", realRustc(), err))
		return 1
	}
	return 0
}
