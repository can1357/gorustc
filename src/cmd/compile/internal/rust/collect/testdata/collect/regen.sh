#!/bin/sh
# Regenerates the *.stderr files: each case is appended to prelude.rs and
# compiled by real rustc, whose #[rustc_dump_*] output the tests compare
# against. Any other compiler error is reported (the case must be valid).
set -e
TC=${TC:-$HOME/.rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu}
cd "$(dirname "$0")"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
for f in *.rs; do
	[ "$f" = prelude.rs ] && continue
	if grep -q '^// rustc: skip' "$f"; then
		rm -f "${f%.rs}.stderr"
		continue
	fi
	# Crate attribute lines of a case go first (core_test.go caseSource).
	{ grep '^#!\[' "$f" || true; cat prelude.rs; grep -v '^#!\[' "$f" || true; } > "$tmp/a.rs"
	"$TC/bin/rustc" --crate-type lib --crate-name a --edition 2024 --emit metadata \
		-o "$tmp/a.rmeta" "$tmp/a.rs" 2> "$tmp/err" || true
	sed "s|$tmp/||g" "$tmp/err" > "${f%.rs}.stderr"
	if grep -v 'aborting due' "${f%.rs}.stderr" | grep -q '^error\(\[E[0-9]*\]\)\?: [^r]'; then
		echo "$f: unexpected rustc errors:" >&2
		grep -A5 '^error\(\[E[0-9]*\]\)\?: [^r]' "${f%.rs}.stderr" >&2
	fi
done
