#!/bin/sh
# Regenerates expected.txt: whether real rustc accepts each probe. The probes
# pin the rules crate_may_have_incoherent_impls relies on: which crates may
# contain incoherent inherent impls, decided from attributes alone.
set -u
TC=${TC:-$HOME/.rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu}
cd "$(dirname "$0")"
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
"$TC/bin/rustc" --edition 2021 -A internal_features --out-dir "$out" a.rs || exit 1
{
	for f in b_allowed b_empty b_missing_attr b_no_marker b_prim_missing_attr core_prims; do
		if "$TC/bin/rustc" --edition 2021 -A internal_features --out-dir "$out" -L "$out" "$f.rs" 2>"$out/$f.err"; then
			echo "$f: accepted"
		else
			echo "$f: rejected: $(grep -m1 '^error' "$out/$f.err")"
		fi
	done
} >expected.txt
