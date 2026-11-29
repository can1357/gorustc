#!/bin/sh
# Regenerates the golden expansion traces in golden/ from the cases in
# cases/ with the real rustc (trace_macros). Usage: sh gen.sh [case.rs...]
# TC must point at the nightly toolchain the port follows; it defaults to
# nightly-2026-11-08.
#
# A case's first line may be `// edition:YYYY` (default 2021). Golden file
# format: `== L:C` starts the notes of one outermost invocation (its
# location); `> text` starts a note, `| text` continues it.
set -e
cd "$(dirname "$0")"
TC=${TC:-$HOME/.rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu}
if [ $# -eq 0 ]; then set -- cases/*.rs; fi
for f in "$@"; do
	name=$(basename "$f" .rs)
	ed=$(sed -n '1s|^// edition:\([0-9]*\).*|\1|p' "$f")
	ed=${ed:-2021}
	# Resolution errors (coded `error[E....]`) are irrelevant to the traces;
	# so are unresolved (non-local) macros; other uncoded errors are syntax or
	# macro errors and invalidate the case.
	"$TC/bin/rustc" --edition "$ed" --crate-type lib --crate-name "$name" \
		-Zunpretty=expanded "$f" >/dev/null 2>"golden/$name.stderr" || true
	if grep '^error: ' "golden/$name.stderr" | grep -v '^error: aborting due to' | grep -qv '^error: cannot find macro'; then
		grep -A12 '^error: ' "golden/$name.stderr" >&2
		echo "gen.sh: rustc failed on $f" >&2
		exit 1
	fi
	awk '
		/^note: trace_macro$/ { intrace = 1; wantloc = 1; innote = 0; next }
		/^(error|warning)/ { intrace = 0; innote = 0; next }
		!intrace { next }
		wantloc && /^ *--> / { n = split($2, a, ":"); print "== " a[n-1] ":" a[n]; wantloc = 0; next }
		/^ *= note: / { w = index($0, "= note: ") + 7; print "> " substr($0, w + 1); innote = 1; next }
		innote && substr($0, 1, w) ~ /^ *$/ && length($0) > w { print "| " substr($0, w + 1); next }
		{ innote = 0 }
	' "golden/$name.stderr" >"golden/$name.txt"
	rm "golden/$name.stderr"
done
