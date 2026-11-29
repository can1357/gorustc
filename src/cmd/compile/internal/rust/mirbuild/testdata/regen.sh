#!/bin/sh
# Regenerates testdata/golden (and testdata/raw) from real rustc's
# -Zdump-mir=built output. Set TC to the pinned nightly toolchain directory
# if it is not ~/.rustup/toolchains/nightly-2026-11-08-x86_64-unknown-linux-gnu.
set -e
cd "$(dirname "$0")/.."
GO=${GO:-$(cd ../../../../.. && pwd)/../bin/go}
exec "$GO" test . -count=1 -run 'TestRegenGoldens$' -update
