// edition:2024
// rustc-flags: --test
#![feature(test)]
extern crate test;
#[bench]
fn bench_add(b: &mut test::Bencher) { b.iter(|| 1 + 1) }
#[test]
fn t() {}
