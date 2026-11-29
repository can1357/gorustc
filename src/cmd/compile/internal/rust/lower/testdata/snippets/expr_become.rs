#![feature(explicit_tail_calls)]
fn f(n: u32) -> u32 { if n == 0 { 0 } else { become f(n - 1) } }
