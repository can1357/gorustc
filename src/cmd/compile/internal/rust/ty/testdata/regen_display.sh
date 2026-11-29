#!/bin/sh
# Regenerates display.golden from the real rustc: the type of every
# `let vNN` binding of display.rs as printed by -Zunpretty=hir,typed
# (rustc Display, trimmed paths) and by -Zunpretty=mir local declarations
# (Display under with_no_trimmed_paths). Run from this directory.
set -e
TC=${TC:-$HOME/.rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
"$TC/bin/rustc" --edition 2024 -Awarnings -Zunpretty=hir,typed display.rs > "$tmp/display.hir"
"$TC/bin/rustc" --edition 2024 -Awarnings -Zunpretty=mir display.rs > "$tmp/display.mir"
python3 display_extract.py "$tmp/display.hir" "$tmp/display.mir" > display.golden
