#!/bin/sh
# Regenerates the golden files of the differential tests: for every
# testdata/<area>/*.rs, runs the reference rustc with -Zunpretty=expanded and
# stores the output next to it as <name>.expanded. A first line
# `// edition:YYYY` selects the edition (default 2021); a line
# `// rustc-flags: ...` adds flags (e.g. --test, --cfg foo).
# Usage: sh testdata/gen_golden.sh [area...]   (from the package directory)
set -e
TC=${TC:-$HOME/.rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu}
cd "$(dirname "$0")"
areas="$*"
[ -n "$areas" ] || areas=$(for d in */; do echo "${d%/}"; done)
for area in $areas; do
	for f in "$area"/*.rs; do
		[ -e "$f" ] || continue
		ed=$(sed -n '1s#^// edition:\([0-9]*\).*#\1#p' "$f")
		[ -n "$ed" ] || ed=2021
		flags=$(sed -n 's#^// rustc-flags: \(.*\)#\1#p' "$f" | head -1)
		ct="--crate-type lib"
		case "$flags" in *--crate-type*) ct= ;; esac
		# shellcheck disable=SC2086
		TEST_VAR="$(printf 'hello\n"x"')" "$TC/bin/rustc" -Zunpretty=expanded --edition "$ed" $ct \
			--crate-name t $flags "$f" > "${f%.rs}.expanded"
	done
done
