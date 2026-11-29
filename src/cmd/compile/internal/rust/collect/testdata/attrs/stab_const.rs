// Probe: const stability (const checking runs only on otherwise clean crates).
#![allow(unused)]
extern crate stab_lib;
const C: u32 = stab_lib::smod::cfn(); // probe: const smod::cfn
fn main() {}
