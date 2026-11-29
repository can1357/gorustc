package mono

import (
	"io"
	"slices"
	"strings"

	"cmd/compile/internal/rust/middle"
	"cmd/compile/internal/rust/mir"
)

var linkageAbbrev = [...]string{
	mir.LinkageExternal:            "External",
	mir.LinkageAvailableExternally: "Available",
	mir.LinkageCommon:              "Common",
	mir.LinkageExternalWeak:        "ExternalWeak",
	mir.LinkageInternal:            "Internal",
	mir.LinkageLinkOnceAny:         "OnceAny",
	mir.LinkageLinkOnceODR:         "OnceODR",
	mir.LinkageWeakAny:             "WeakAny",
	mir.LinkageWeakODR:             "WeakODR",
}

// PrintMonoItems writes the items of p in the format of rustc
// -Zprint-mono-items: one sorted line `MONO_ITEM <item> @@ <cgu>[<linkage>]`
// per item, with rustc's item text (`fn foo::<i32>`, `static BAR`, `fn
// core::ptr::drop_glue::<T> - shim(Some(T))`, `global_asm`). The codegen
// unit names are gorustc's (`cgu.N`), not rustc's `<crate>.<hash>-cgu.N`;
// differential tests compare the text before ` @@`.
func PrintMonoItems(tcx *middle.Ctxt, w io.Writer, p *middle.MonoItemPartitions) error {
	lines := make([]string, 0, len(p.AllMonoItems))
	for _, cgu := range p.CodegenUnits {
		for _, it := range cgu.Items {
			lines = append(lines, tcx.MonoItemString(it)+" @@ "+cgu.Name+"["+linkageAbbrev[cgu.Data[it].Linkage]+"]")
		}
	}
	slices.Sort(lines)
	var b strings.Builder
	for _, l := range lines {
		b.WriteString("MONO_ITEM ")
		b.WriteString(l)
		b.WriteByte('\n')
	}
	_, err := io.WriteString(w, b.String())
	return err
}
