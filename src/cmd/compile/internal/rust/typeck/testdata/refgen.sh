#!/bin/sh
# Regenerates the real-rustc reference data of the typeck harness: for every
# testdata/bodies/X.rs, the crate prelude.rs + X.rs is checked to compile
# (--emit=metadata) and printed with -Zunpretty=hir,typed into X.hir_typed
# and -Zunpretty=thir-tree into X.thir_tree.
#
# The crate is compiled as t.rs from a scratch directory, so spans read
# t.rs:LINE:COL. Only the test body's part is kept: X.hir_typed starts at
# the prelude's end marker comment, X.thir_tree keeps the bodies whose
# first span lies after the prelude.
#
# The edition is read from an optional first line `//@ edition: N`
# (default 2024).
#
# Usage: testdata/refgen.sh [X.rs ...]   (default: every body file)
# Environment: TC (rustup toolchain dir), SCRATCH (scratch dir).
set -eu

TC=${TC:-$HOME/.rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu}
RUSTC="$TC/bin/rustc"
here=$(cd "$(dirname "$0")" && pwd)
scratch=${SCRATCH:-$(mktemp -d)}
mkdir -p "$scratch"
marker='// ---- end of prelude ----'
prelude_lines=$(wc -l < "$here/prelude.rs")

if [ $# -eq 0 ]; then
	set -- "$here"/bodies/*.rs
fi

for f in "$@"; do
	name=$(basename "$f" .rs)
	out="$here/bodies/$name"
	ed=$(sed -n '1s|^//@ edition: *\([0-9][0-9]*\).*$|\1|p' "$f")
	ed=${ed:-2024}
	dir="$scratch/$name"
	mkdir -p "$dir"
	cat "$here/prelude.rs" "$f" > "$dir/t.rs"
	if ! (cd "$dir" && "$RUSTC" --crate-type lib --edition "$ed" --emit=metadata -o t.rmeta t.rs); then
		echo "refgen: $f does not compile with $RUSTC" >&2
		exit 1
	fi
	(cd "$dir" && "$RUSTC" --crate-type lib --edition "$ed" -Zunpretty=hir,typed t.rs 2>/dev/null) > "$dir/full.hir_typed"
	if ! grep -qF "$marker" "$dir/full.hir_typed"; then
		echo "refgen: prelude end marker missing from the hir,typed output of $f" >&2
		exit 1
	fi
	sed -n "\\|$marker|,\$p" "$dir/full.hir_typed" | sed "s|$dir/||g" > "$out.hir_typed"
	(cd "$dir" && "$RUSTC" --crate-type lib --edition "$ed" -Zunpretty=thir-tree t.rs 2>/dev/null) > "$dir/full.thir_tree"
	awk -v lim="$prelude_lines" '
		function flush() { if (keep) printf "%s", buf; buf = ""; keep = 0; decided = 0 }
		/^DefId\(/ { flush() }
		{
			buf = buf $0 "\n"
			if (!decided && match($0, /t\.rs:[0-9]+:/)) {
				line = substr($0, RSTART + 5, RLENGTH - 6) + 0
				keep = line > lim
				decided = 1
			}
		}
		END { flush() }
	' "$dir/full.thir_tree" | sed "s|$dir/||g" > "$out.thir_tree"
	echo "refgen: $name (edition $ed)"
done
