// Probe: #[rustc_main] takes precedence over `fn main`.
#![feature(rustc_attrs)]
#![allow(internal_features, dead_code)]
#[rustc_main]
fn other() { println!("rustc_main"); }
fn main() { println!("main"); }
