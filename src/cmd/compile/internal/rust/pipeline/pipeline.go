// Package pipeline wires the compiler stages together: it registers every
// stage's query providers, the debug dump modes (`-Zunpretty=<mode>`) and the
// whole-program compilation entry with the driver.
//
// It is the only package that imports all stages; stages never import each
// other's implementations (they communicate through middle queries), and
// none of them imports this package.
package pipeline

import (
	"cmd/compile/internal/rust/collect"
	"cmd/compile/internal/rust/driver"
	layoutcompute "cmd/compile/internal/rust/layout/compute"
	"cmd/compile/internal/rust/mangle"
	"cmd/compile/internal/rust/mirbuild"
	"cmd/compile/internal/rust/mirxform"
	"cmd/compile/internal/rust/mono"
	"cmd/compile/internal/rust/resolve"
	"cmd/compile/internal/rust/session"
	"cmd/compile/internal/rust/syntax"
	"cmd/compile/internal/rust/thirbuild"
	"cmd/compile/internal/rust/traits"
	"cmd/compile/internal/rust/tyutil"
)

// Install registers providers, dump modes and the compilation pipeline. The
// compiler binary calls it once before handing control to the driver.
func Install() {
	collect.Provide()
	traits.Register()
	tyutil.Provide()
	layoutcompute.Register()
	thirbuild.Provide()
	mirbuild.Provide()
	mirxform.Provide()
	mangle.Provide()
	mono.Provide()

	installSemanticStages()

	driver.RegisterUnpretty("normal", unprettyNormal)
	driver.RegisterUnpretty("expanded", resolve.UnprettyExpanded)
}

// unprettyNormal pretty-prints the root crate file as parsed, without
// expansion: the equivalent of `rustc -Zunpretty=normal`.
func unprettyNormal(sess *session.Session) (string, error) {
	root := sess.Graph.Crate(sess.Graph.Root)
	file, err := sess.Sources.LoadFile(root.RootFile, root.Num, root.Edition)
	if err != nil {
		return "", err
	}
	krate, err := syntax.ParseFile(syntax.NewParseSess(sess.Sources), file)
	if err != nil {
		return "", err
	}
	return syntax.PrintCrate(krate, syntax.PrintCrateOptions{
		SourceMap: sess.Sources,
		File:      file,
		Edition:   root.Edition,
	}), nil
}
