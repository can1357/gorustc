#!/bin/sh
# Regenerates the *.out files of the attribute probes with real rustc. The
# Go tests (attrs_test.go, codegen_attrs_test.go, stability_test.go,
# entry_test.go, nativelibs_test.go, upvars_test.go) compare gorustc's
# parsed attributes against them.
set -eu
TC=${TC:-$HOME/.rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu}
RUSTC="$TC/bin/rustc --edition 2024 -C panic=abort"
cd "$(dirname "$0")"
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT

# repr: "Type size align" per probe type.
$RUSTC -o "$out/repr" repr.rs
"$out/repr" >repr.out

# Symbols: "kind name" of the defined and undefined symbols, plus the
# section of each symbol from objdump.
$RUSTC --crate-type=lib --emit=obj -o "$out/syms.o" syms.rs
nm "$out/syms.o" | awk '{ if (NF == 2) print $1, $2; else print $2, $3 }' |
	sed -E 's/_RNvCs[0-9A-Za-z]+_7___rustc/__rustc_internal:/; s/_rust_extern_with_linkage_[0-9a-f]+_/_rust_extern_with_linkage_/' |
	grep -v -e ' _R' -e ' _ZN' | sort >syms.out
objdump -t "$out/syms.o" | awk '$NF ~ /^(sect_fn|SECT_STATIC|USED_STATIC|nm_fn)$/ { print "section", $NF, $(NF-2) }' |
	sort >>syms.out
$RUSTC --crate-type=lib --emit=obj -o "$out/weak.o" weak.rs
nm "$out/weak.o" | awk 'NF == 3 && $2 == "T" { print $2, $3 }' |
	sed -E 's/_RNvCs[0-9A-Za-z]+_7___rustc/__rustc_internal:/' | grep -v '_ZN' | sort >weak.out

# LLVM function attributes: "fn attr-of-interest..." for closures and
# their parents.
ir_attrs() {
	python3 - "$1" <<'EOF'
import re, sys
ir = open(sys.argv[1]).read()
groups = dict(re.findall(r'^attributes #(\d+) = \{ (.*) \}$', ir, re.M))
for name, gid in re.findall(r'^define [^@]*@"?([^"(]+)"?\(.*\) [^{#]*#(\d+)', ir, re.M):
    a = groups[gid]
    tf = re.search(r'"target-features"="([^"]*)"', a)
    flags = []
    if tf and '+avx2' in tf.group(1).split(','): flags.append('avx2')
    if 'optsize' in a.split(): flags.append('optsize')
    if '"no-builtins"' in a: flags.append('no-builtins')
    if 'alwaysinline' in a.split(): flags.append('alwaysinline')
    print(name, ' '.join(flags) or '-')
EOF
}
# -Cno-prepopulate-passes keeps the #[inline(always)] closure defined.
$RUSTC --crate-type=lib --emit=llvm-ir -C opt-level=0 -C no-prepopulate-passes -o "$out/tf.ll" tf.rs
ir_attrs "$out/tf.ll" | grep -v -e '^_ZN' -e '^_RN[a-zA-Z]*Cs[0-9A-Za-z]*_4core' |
	sed -E 's/_RNCNvCs[0-9A-Za-z]+_2tf[0-9]+([a-z_]+)s_0B3_/\1::{closure#1}/; s/_RNCNvCs[0-9A-Za-z]+_2tf[0-9]+([a-z_]+)0B3_/\1::{closure#0}/' |
	sort >tf.out
$RUSTC --crate-type=lib --emit=llvm-ir -C opt-level=0 -o "$out/nob.ll" nob.rs
ir_attrs "$out/nob.ll" | sort >nob.out

# track_caller inheritance and closures: the probe prints whether the
# reported caller line is the call site.
$RUSTC -o "$out/tc" tc.rs
"$out/tc" >tc.out

# Entry points.
{
	for f in ent_rustc_main ent_use ent_nested; do
		$RUSTC -o "$out/$f" $f.rs 2>/dev/null
		echo "$f: $("$out/$f")"
	done
} >entry.out

# Native libraries: the `-l` flags of the crate's own #[link] attributes,
# in order (std's follow).
$RUSTC --crate-type=staticlib --print native-static-libs -o "$out/libnl.a" nl.rs 2>&1 |
	sed -n 's/^note: native-static-libs: //p' >nl.out

# Upvars: closure sizes (8 bytes per by-reference capture).
$RUSTC -o "$out/up" up.rs
"$out/up" >up.out

# Stability: for each tagged use, the unstable feature rustc reports, or
# "stable".
stab_report() {
	python3 - "$1" "$2" <<'EOF'
import re, sys
src, errs = open(sys.argv[1]).read().splitlines(), open(sys.argv[2]).read()
bad = {}
for line, feat in re.findall(r':(\d+):\d+: error\[E0658\]: use of unstable (?:library feature|const library feature) `([^`]+)`', errs):
    bad.setdefault(int(line), feat)
for line in re.findall(r':(\d+):\d+: error: `[^`]+` is not yet stable as a const fn', errs):
    bad.setdefault(int(line), 'const-unstable')
for i, l in enumerate(src, 1):
    m = re.search(r'// probe: (.*)$', l)
    if m: print(m.group(1), bad.get(i, 'stable'))
EOF
}
$RUSTC --crate-type=rlib -o "$out/libstab_lib.rlib" stab_lib.rs
$RUSTC --error-format=short -L "$out" --extern stab_lib="$out/libstab_lib.rlib" -o "$out/stab_use" stab_use.rs 2>"$out/stab.err" || true
stab_report stab_use.rs "$out/stab.err" >stab.out
$RUSTC --error-format=short -L "$out" --extern stab_lib="$out/libstab_lib.rlib" -o "$out/stab_const" stab_const.rs 2>"$out/stabc.err" || true
stab_report stab_const.rs "$out/stabc.err" >>stab.out
$RUSTC -Zforce-unstable-if-unmarked --crate-type=rlib -o "$out/libfu_lib.rlib" fu_lib.rs
$RUSTC --error-format=short -L "$out" --extern fu_lib="$out/libfu_lib.rlib" -o "$out/fu_use" fu_use.rs 2>"$out/fu.err" || true
stab_report fu_use.rs "$out/fu.err" >fu.out
