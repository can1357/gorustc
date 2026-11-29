package mirxform

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
	"cmd/compile/internal/rust/mirutil"
)

// newPipeline returns the pipeline the providers run: it writes rustc
// -Zdump-mir files when -Zdump-mir=FILTERS is given.
func newPipeline(tcx *middle.Ctxt) *pipeline {
	return &pipeline{tcx: tcx, dump: zDumpMir(tcx)}
}

// zDumpMir returns the Dumper of -Zdump-mir=FILTERS (rustc MirDumper),
// writing `<crate>.<item>.<dialect>-<phase>-<count>.<pass>.<before|after>.mir`
// files into -Zdump-mir-dir (default mir_dump), or nil without
// -Zdump-mir. FILTERS is `|`-separated alternatives of `&`-separated
// substrings, each matching the pass name or the item path, or `all`.
// The pass counter restarts in each query, so numbers after a query
// boundary may differ from rustc's.
func zDumpMir(tcx *middle.Ctxt) Dumper {
	z := tcx.Sess().Opts.ZFlags
	filters, ok := z["dump-mir"]
	if !ok {
		return nil
	}
	dir := z["dump-mir-dir"]
	if dir == "" {
		dir = "mir_dump"
	}
	// rustc numbers the passes of a phase from 1, after its phase dump (0).
	count := 1
	return func(pass, dis string, body *mir.Body) {
		isPhase := pass == body.Phase.Name()
		if isPhase {
			count = 0
		}
		def := body.Source.DefId()
		path := tcx.DefPathStr(def)
		if dumpEnabled(filters, pass, path) {
			d, p := phaseIndex(body.Phase)
			promoted := ""
			if pr, ok := body.Source.Promoted.Get(); ok {
				promoted = fmt.Sprintf("-promoted[%d]", pr)
			}
			name := fmt.Sprintf("%s.%s%s.%d-%d-%03d.%s.%s.mir", tcx.CrateName(def.Krate), filenameFriendly(path), promoted, d, p, count, pass, dis)
			var sb strings.Builder
			fmt.Fprintf(&sb, "// MIR for `%s", path)
			if pr, ok := body.Source.Promoted.Get(); ok {
				fmt.Fprintf(&sb, "::promoted[%d]", pr)
			}
			fmt.Fprintf(&sb, "` %s %s\n\n", dis, pass)
			sb.WriteString(mirutil.PrintBody(tcx, body))
			// Dumping is best effort, as in rustc.
			if os.MkdirAll(dir, 0o777) == nil {
				os.WriteFile(filepath.Join(dir, name), []byte(sb.String()), 0o666)
			}
		}
		if isPhase {
			count = 1
		} else if dis == "after" {
			count++
		}
	}
}

// dumpEnabled is rustc's -Zdump-mir filter test.
func dumpEnabled(filters, pass, path string) bool {
	for or := range strings.SplitSeq(filters, "|") {
		all := true
		for and := range strings.SplitSeq(or, "&") {
			and = strings.TrimSpace(and)
			if and != "all" && !strings.Contains(pass, and) && !strings.Contains(path, and) {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}

// filenameFriendly turns an item path into a file name component
// (rustc to_filename_friendly_no_crate, approximately): the crate prefix
// is dropped and path separators become `-`.
func filenameFriendly(path string) string {
	if i := strings.Index(path, "::"); i >= 0 && !strings.ContainsAny(path[:i], "<{ ") {
		path = path[i+2:]
	}
	r := strings.NewReplacer("::", "-", "<", "_", ">", "_", " ", "", "{", "", "}", "", "#", "", "/", "_", "&", "_", "'", "")
	return r.Replace(path)
}

// phaseIndex is rustc MirPhase::index: (dialect, phase) numbers.
func phaseIndex(p mir.MirPhase) (int, int) {
	switch p {
	case mir.PhaseBuilt:
		return 1, 1
	case mir.PhaseAnalysisInitial:
		return 2, 1
	case mir.PhaseAnalysisPostCleanup:
		return 2, 2
	case mir.PhaseRuntimeInitial:
		return 3, 1
	case mir.PhaseRuntimePostCleanup:
		return 3, 2
	}
	return 3, 3
}
