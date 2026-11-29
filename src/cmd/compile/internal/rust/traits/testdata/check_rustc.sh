#!/bin/sh
# Validates the trait-solver scenario expectations against real rustc.
# Regenerate the files first:
#   TRAITS_WRITE_RS=1 go test -run TestWriteRustValidation cmd/compile/internal/rust/traits
# Every *_ok.rs must compile; every *_badN.rs must fail to compile with a
# trait-system or type-mismatch error.
set -u
TC=${TC:-$HOME/.rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu}
dir=$(dirname "$0")/rs
out=$(mktemp -d)
fail=0
n=0
for f in "$dir"/*.rs; do
	n=$((n+1))
	if "$TC/bin/rustc" --edition 2024 --crate-type lib --emit=metadata -o "$out/x.rmeta" "$f" >"$out/log" 2>&1; then
		ok=1
	else
		ok=0
	fi
	case "$f" in
	*_ok.rs)
		if [ $ok = 0 ]; then echo "FAIL (expected to compile): $f"; sed -n 1,30p "$out/log"; fail=$((fail+1)); fi ;;
	*)
		if [ $ok = 1 ]; then echo "FAIL (expected an error): $f"; fail=$((fail+1));
		# The error must be a trait/type error, not an unrelated mistake.
		elif grep '^error' "$out/log" | grep -v 'aborting due to' | grep -qvE 'E0277|E0282|E0283|E0275|E0308|E0038|E0525|E0271|E0119|cannot be (sent|shared) between threads safely'; then
			echo "FAIL (unexpected kind of error): $f"; grep '^error' "$out/log"; fail=$((fail+1)); fi ;;
	esac
done
rm -rf "$out"
echo "$n files, $fail failures"
[ $fail = 0 ]
