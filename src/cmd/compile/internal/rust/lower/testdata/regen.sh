#!/bin/sh
# Regenerates the golden files of package lower's differential tests from
# the real rustc. Usage: ./regen.sh  (from this directory)
#   t0/*.expanded.rs  rustc -Zunpretty=expanded of tests/run-pass/t0-*.rs (lowering input)
#   t0/*.hir          rustc -Zunpretty=hir of the same fixtures
#   snippets/*.expanded  rustc -Zunpretty=expanded of snippets/*.rs (lowering input)
#   snippets/*.hir       rustc -Zunpretty=hir of snippets/*.rs
# A snippet's edition comes from a `// edition: N` line (default 2024).
set -e
TC=${TC:-$HOME/.rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu}
RUSTC="$TC/bin/rustc"
FIX=../../../../../../../../tests/run-pass
for f in $FIX/t0-*.rs; do
	b=$(basename "$f" .rs)
	"$RUSTC" --edition 2021 --crate-type bin -Zunpretty=expanded "$f" > "t0/$b.expanded.rs"
	"$RUSTC" --edition 2021 --crate-type bin -Zunpretty=hir "$f" > "t0/$b.hir"
done
for f in snippets/*.rs; do
	[ -e "$f" ] || continue
	ed=$(sed -n 's,^// edition: *\([0-9]*\).*,\1,p' "$f" | head -1)
	"$RUSTC" --edition "${ed:-2024}" --crate-type lib -Zunpretty=expanded "$f" > "${f%.rs}.expanded" 2>/dev/null || true
	"$RUSTC" --edition "${ed:-2024}" --crate-type lib -Zunpretty=hir "$f" > "${f%.rs}.hir" 2>/dev/null || true
done
# */*.hirorder: per owner, the node kinds of rustc's -Zunpretty=hir-tree in
# HirId order without lifetimes (TestHirIdOrderVsRustc).
(cd ../../../../../.. && GORUSTC_REGEN_HIRORDER=1 TC="$TC" ../bin/go test -count=1 -run TestRegenHirOrder cmd/compile/internal/rust/lower)
