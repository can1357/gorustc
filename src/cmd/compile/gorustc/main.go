// Command gorustc is a Rust compiler on the Go compiler backend. It accepts
// rustc's command line, so cargo can use it as RUSTC; see package
// cmd/compile/internal/rust/driver.
//
// Profiling of the compiler itself is controlled by environment variables,
// so that it also works when cargo runs the compiler:
//
//	GORUSTC_CPUPROFILE=file   write a pprof CPU profile of the whole run
//	GORUSTC_MEMPROFILE=file   write a pprof allocation profile at exit
//
// A "%p" in either file name is replaced by the process id, which keeps the
// profiles of concurrent compiler processes apart.
//
// The garbage collector policy is installed by package gcpolicy, which is
// imported for its initialization only: it runs before the compiler's
// packages are initialized (see that package).
package main

import (
	"fmt"
	"os"
	"runtime"
	"runtime/pprof"
	"strconv"
	"strings"

	_ "cmd/compile/gorustc/internal/gcpolicy"
	"cmd/compile/internal/rust/cache"
	"cmd/compile/internal/rust/driver"
	"cmd/compile/internal/rust/pipeline"
)

func main() {
	// The detached compaction helper the cache store starts (see
	// cache.Store.Close): handled before any other start-up work.
	if len(os.Args) > 1 && os.Args[1] == cache.CompactArg {
		if err := cache.RunCompactHelper(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	stop := startProfiles()
	pipeline.Install()
	code := driver.Main(os.Args[1:])
	stop()
	os.Exit(code)
}

// startProfiles starts the profiles requested through the environment and
// returns the function that finishes and writes them.
func startProfiles() (stop func()) {
	cpuPath := profilePath("GORUSTC_CPUPROFILE")
	memPath := profilePath("GORUSTC_MEMPROFILE")
	var cpuFile *os.File
	if cpuPath != "" {
		f, err := os.Create(cpuPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gorustc: GORUSTC_CPUPROFILE: %v\n", err)
		} else if err := pprof.StartCPUProfile(f); err != nil {
			fmt.Fprintf(os.Stderr, "gorustc: GORUSTC_CPUPROFILE: %v\n", err)
			f.Close()
		} else {
			cpuFile = f
		}
	}
	if memPath != "" {
		runtime.MemProfileRate = 64 << 10
	}
	return func() {
		if cpuFile != nil {
			pprof.StopCPUProfile()
			cpuFile.Close()
		}
		if memPath != "" {
			f, err := os.Create(memPath)
			if err != nil {
				fmt.Fprintf(os.Stderr, "gorustc: GORUSTC_MEMPROFILE: %v\n", err)
				return
			}
			if err := pprof.Lookup("allocs").WriteTo(f, 0); err != nil {
				fmt.Fprintf(os.Stderr, "gorustc: GORUSTC_MEMPROFILE: %v\n", err)
			}
			f.Close()
		}
	}
}

// profilePath returns the file name configured by the environment variable
// key, with "%p" replaced by the process id, or "" if the variable is unset.
func profilePath(key string) string {
	p := os.Getenv(key)
	if p == "" {
		return ""
	}
	return strings.ReplaceAll(p, "%p", strconv.Itoa(os.Getpid()))
}
