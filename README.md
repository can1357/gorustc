# gorustc

A Rust compiler made out of the Go compiler. It's a joke experiment, but it sort of works.

rustc's front and middle end (parser, macro expansion, name resolution, type and trait checking,
MIR, monomorphization) were ported to Go package by package, following the rustc sources. The
resulting MIR is lowered into the Go compiler's SSA backend, which emits x86-64 code, and an
in-process ELF linker produces the binary. That's about 250k lines of Go in
[`src/cmd/compile/internal/rust`](src/cmd/compile/internal/rust), plus small patches to Go's
SSA, ABI and assembler so they can handle foreign calling conventions and unwinding. A swarm of
coding agents wrote all of it in one night.

`gorustc` accepts rustc's command line, so cargo can use it as `RUSTC`.

## Does it work?

Sort of.

- 191 of 191 test programs compile, and their output matches what the rustc-built version prints.
- It passes 3463 of the 3468 stable rustc UI tests it was run against (99.9%).
- 17 crates of a real Cargo workspace (658 crates in total) build, and their test suites give
  the same results as when built with rustc. The biggest one doesn't link yet, and getting that
  far takes 52 GB of RAM.

What it doesn't do:

- **No borrow checker.** Lifetimes are erased, so it accepts programs that rustc rejects, and a
  bad program usually gets an internal compiler error instead of a diagnostic. Check your code
  with rustc and build it with gorustc.
- **Only `x86_64-unknown-linux-gnu`.** There's no f16 or f128, some SIMD intrinsics are missing,
  and only the SysV ABI is supported.
- **Pinned to `nightly-2026-11-08`.** std is compiled from that toolchain's `rust-src`, and build
  scripts and proc macros still go through the real rustc.
- **No separate compilation.** Library crates come out as manifests, and the final binary
  compiles the whole crate graph in one process. That's where the memory goes.

## Benchmarks

**Compile time** (wall time and peak memory; median of 5 interleaved runs on a shared machine,
`GOMAXPROCS=8`, rustc `nightly-2026-11-08`). The "prebuilt std" column uses
`GORUSTC_SYSROOT_CACHE=on`, which compiles std once into a cached shared library instead of
compiling it again in every build.

| | rustc | gorustc | gorustc, prebuilt std |
|---|---|---|---|
| `--version` | 6.0 ms / 36 MB | 3.1 ms / 22 MB | 3.1 ms / 22 MB |
| hello world → executable | 48.6 ms / 102 MB | 2.08 s / 2.07 GB | 40.4 ms / 150 MB |
| `cargo test` rebuild after a 1-line edit | 394 ms / 371 MB | 2.89 s / 2.98 GB | 375 ms / 500 MB |
| … time spent in compiler processes | 404 ms | 2.75 s | 237 ms |

On a clean build of the same crate with the prebuilt std, gorustc took 2.2 s and 2.8 CPU-s,
against rustc's 4.3 s and 9.7 CPU-s. Against rustc's fat-LTO release profile it's about twice as
fast (7.8 s vs 15.3 s cold), mostly because it barely optimizes.

**Speed of the generated code** (CPU-bound micro-benchmarks, best of 3, CPU-seconds):

| program | rustc `-O` | gorustc `-O3` | slowdown |
|---|---|---|---|
| nqueens | 0.27 | 0.87 | 3.2× |
| bigint | 0.87 | 3.99 | 4.6× |
| maps (`HashMap` + `BTreeMap`) | 0.66 | 3.48 | 5.3× |
| sorts | 0.39 | 3.59 | 9.2× |

gorustc at `-O3` runs at about the speed of rustc at `-O0`. Real test suites range from no
difference (I/O-bound) to 30× slower. Nothing gets inlined across functions, Go's backend
doesn't vectorize, and std goes through the same backend as everything else.

## Building

You need an x86-64 Linux host with a Go toolchain for bootstrapping, and the pinned Rust nightly:

```sh
rustup toolchain install nightly-2026-11-08 --component rust-src
cd src && ./make.bash
../bin/go build -o ../bin/gorustc cmd/compile/gorustc
```

```sh
gorustc hello.rs -o hello
RUSTC=/path/to/gorustc cargo build --target x86_64-unknown-linux-gnu
```

With `--target`, crates for the target are compiled by gorustc, while host builds (build scripts
and proc macros) are passed on to the real rustc. `GORUSTC_TOOLCHAIN` overrides where the
toolchain is looked up.

## Upstream

This is a fork of [Go](https://go.dev) at
[`fed3b0a`](https://github.com/golang/go/commit/fed3b0a298464457c58d1150bdb3942f22bd6220).
Go is distributed under the BSD-style license in [LICENSE](LICENSE).
