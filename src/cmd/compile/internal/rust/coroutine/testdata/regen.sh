#!/bin/sh
# Regenerates the rustc dumps in testdata/dumps from testdata/src with the
# pinned nightly (design.md §2). For every coroutine: the body before and
# after StateTransform (NAME.before.mir, NAME.after.mir), its drop shim
# (NAME.drop.mir) and future_drop_poll proxy (NAME.drop_proxy.mir). For the
# coroutines of async closures also the raw built by-ref body
# (NAME.raw_built.mir, gorustc's mir_built), the same body after rustc's
# mir_built passes (NAME.built.mir, the SimplifyCfg-initial output) and the
# synthetic by-move body (NAME.built.mir of `{synthetic#0}`); for async closures the
# ConstructCoroutineInClosureShim bodies (NAME.by_move.mir,
# NAME.by_ref.mir).
set -e
cd "$(dirname "$0")"
TC=${TC:-$HOME/.rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
rm -rf dumps && mkdir dumps
for f in src/*.rs; do
	n=$(basename "$f" .rs)
	"$TC/bin/rustc" --edition 2024 -Zmir-opt-level=0 \
		-Zdump-mir='built|SimplifyCfg-initial|StateTransform|coroutine_drop|coroutine_closure_by_move|coroutine_closure_by_ref' \
		-Zdump-mir-dir="$tmp/$n" --crate-name "$n" --out-dir "$tmp" "$f"
	for d in "$tmp/$n"/*.mir; do
		b=$(basename "$d")
		case "$b" in
		*StateTransform.before.mir) grep -q '^yields ' "$d" || continue ;;
		*StateTransform.after.mir) grep -q 'coroutine layout' "$d" || continue ;;
		*"{synthetic#"*.built.after.mir) ;;
		*"}-{closure#"*SimplifyCfg-initial.after.mir) grep -q '^yields ' "$d" || continue ;;
		*"}-{closure#"*.1-1-000.built.after.mir) grep -q '^yields ' "$d" || continue ;;
		*coroutine_drop*|*coroutine_closure_by_*) ;;
		*) continue ;;
		esac
		cp "$d" "dumps/$(echo "$b" | sed -e 's/[{}#]/_/g' \
			-e 's/\.[0-9]-[0-9]-[0-9]*\.StateTransform//' \
			-e 's/\.[0-9]-[0-9]-[0-9]*\.SimplifyCfg-initial\.after/.built/' \
			-e 's/\.1-1-000\.built\.after/.raw_built/' \
			-e 's/\.-------\.built\.after/.built/' \
			-e 's/\.-------\.coroutine_drop_proxy_async\.0/.drop_proxy/' \
			-e 's/\.-------\.coroutine_drop\.0/.drop/' \
			-e 's/\.-------\.coroutine_closure_\(by_[a-z]*\)\.0/.\1/')"
	done
done
