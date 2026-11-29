#!/bin/sh
# Regenerates rustc_symbols.txt: compiles mangle_test.rs with the real rustc
# (v0 mangling, opt-level 0, object only) and lists every symbol of the
# object with its rustc-demangle forms (see demangle.rs).
set -e
TC=${TC:-$HOME/.rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu}
here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
"$TC/bin/rustc" --edition 2024 --crate-type lib --crate-name mangle_test \
	-Csymbol-mangling-version=v0 -Copt-level=0 -Cmetadata=gorustc --emit=obj \
	"$here/mangle_test.rs" -o "$tmp/mangle_test.o"
RD=$TC/lib/rustlib/src/rust/library/vendor/rustc-demangle-0.1.28
"$TC/bin/rustc" --edition 2015 --crate-type rlib --crate-name rustc_demangle -O --cap-lints allow \
	"$RD/src/lib.rs" -o "$tmp/librustc_demangle.rlib"
"$TC/bin/rustc" --edition 2021 -O "$here/demangle.rs" \
	--extern rustc_demangle="$tmp/librustc_demangle.rlib" -o "$tmp/demangle"
nm "$tmp/mangle_test.o" | awk '{print $NF}' |
	grep -v -e '^\.' -e '^GCC_except_table' -e '^DW\.ref\.' -e '^mangle_test\.' |
	LC_ALL=C sort -u | "$tmp/demangle" > "$here/rustc_symbols.txt"
