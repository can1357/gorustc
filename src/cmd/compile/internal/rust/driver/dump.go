package driver

import (
	"encoding/json"
	"io"
	"os"
	"sort"

	"cmd/compile/internal/rust/session"
)

// graphDump is the JSON shape printed by -Z gorustc-dump-graph.
type graphDump struct {
	Output          string              `json:"output"`
	Kind            string              `json:"kind"`
	Panic           string              `json:"panic"`
	Test            bool                `json:"test,omitempty"`
	PanicAbortTests bool                `json:"panicAbortTests,omitempty"`
	Root            int                 `json:"root"`
	NumCrates       int                 `json:"numCrates"`
	NumSysroot      int                 `json:"numSysroot"`
	NumProcMacros   int                 `json:"numProcMacros"`
	MissingRoots    []string            `json:"missingRootFiles"`
	NativeLibs      []session.NativeLib `json:"nativeLibs"`
	LinkSearch      []string            `json:"linkSearch"`
	LinkArgs        []string            `json:"linkArgs"`
	Crates          []crateDump         `json:"crates"`
}

type crateDump struct {
	Num             int                 `json:"num"`
	Name            string              `json:"name"`
	RootFile        string              `json:"rootFile,omitempty"`
	Edition         string              `json:"edition"`
	Types           []string            `json:"types"`
	Sysroot         bool                `json:"sysroot,omitempty"`
	ProcMacroDylib  string              `json:"procMacroDylib,omitempty"`
	Artifact        string              `json:"artifact,omitempty"`
	StableID        uint64              `json:"stableId"`
	OptLevel        int                 `json:"optLevel"`
	DebugAssertions bool                `json:"debugAssertions,omitempty"`
	OverflowChecks  bool                `json:"overflowChecks,omitempty"`
	Cfg             []string            `json:"cfg"`
	Externs         []externDump        `json:"externs"`
	NativeLibs      []session.NativeLib `json:"nativeLibs,omitempty"`
	EnvVars         int                 `json:"envVars"`
	OutDir          string              `json:"outDir,omitempty"`
}

type externDump struct {
	Name      string `json:"name"`
	Crate     int    `json:"crate"`
	CrateName string `json:"crateName"`
	NoPrelude bool   `json:"noPrelude,omitempty"`
	Private   bool   `json:"private,omitempty"`
	Implicit  bool   `json:"implicit,omitempty"`
}

var crateTypeNames = [...]string{"bin", "rlib", "dylib", "cdylib", "staticlib", "proc-macro"}

func panicName(p session.PanicStrategy) string {
	if p == session.PanicUnwind {
		return "unwind"
	}
	return "abort"
}

// dumpGraph writes the loaded session as indented JSON. Environment
// snapshots are summarised (their size; OUT_DIR is shown) to keep the dump
// readable.
func dumpGraph(w io.Writer, sess *session.Session) error {
	g := sess.Graph
	d := graphDump{
		Output:          sess.Opts.Output,
		Kind:            crateTypeNames[sess.Opts.Kind],
		Panic:           panicName(sess.Opts.Panic),
		Test:            sess.Opts.Test,
		PanicAbortTests: sess.Opts.PanicAbortTests,
		Root:            int(g.Root),
		NumCrates:       len(g.Crates),
		NativeLibs:      sess.Opts.NativeLibs,
		LinkSearch:      sess.Opts.LinkSearch,
		LinkArgs:        sess.Opts.LinkArgs,
	}
	for _, c := range g.Crates {
		cd := crateDump{
			Num:             int(c.Num),
			Name:            c.Name,
			RootFile:        c.RootFile,
			Edition:         c.Edition.String(),
			Sysroot:         c.IsSysroot,
			ProcMacroDylib:  c.ProcMacroDylib,
			Artifact:        c.Artifact,
			StableID:        c.StableID,
			OptLevel:        c.OptLevel,
			DebugAssertions: c.DebugAssertions,
			OverflowChecks:  c.OverflowChecks,
			Cfg:             sortedCfgLines(c.Cfg.Atoms()),
			NativeLibs:      c.NativeLibs,
			EnvVars:         len(c.Env),
			OutDir:          c.Env["OUT_DIR"],
		}
		for _, t := range c.Types {
			cd.Types = append(cd.Types, crateTypeNames[t])
		}
		for _, x := range c.Externs {
			cd.Externs = append(cd.Externs, externDump{Name: x.Name, Crate: int(x.Crate), CrateName: g.Crates[x.Crate].Name,
				NoPrelude: x.NoPrelude, Private: x.Private, Implicit: x.Implicit})
		}
		sort.Slice(cd.Externs, func(i, j int) bool { return cd.Externs[i].Name < cd.Externs[j].Name })
		if c.IsSysroot {
			d.NumSysroot++
		}
		if c.IsProcMacro() {
			d.NumProcMacros++
		}
		if c.RootFile == "" {
			d.MissingRoots = append(d.MissingRoots, c.Name+": no root file recorded")
		} else if _, err := os.Stat(c.RootFile); err != nil {
			d.MissingRoots = append(d.MissingRoots, c.Name+": "+c.RootFile)
		}
		d.Crates = append(d.Crates, cd)
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(d)
}
